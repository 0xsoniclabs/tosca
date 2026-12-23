// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package sfvm

import (
	"testing"

	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/ct/utils"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	"github.com/holiman/uint256"
	"go.uber.org/mock/gomock"
)

// An SSTORE creating a cold slot costs 2100 for the access and 10_000 for the
// write, and 64 state bytes at 1530 gas each.
const (
	sstoreRegularCost = tosca.Gas(2100 + 10_000)
	sstoreStateCost   = tosca.Gas(64 * 1530)
	twoPushesCost     = tosca.Gas(2 * 3)
)

func TestStateGas_IsChargedToTheReservoirAndReported(t *testing.T) {
	const gas = tosca.Gas(200_000)

	tests := map[string]struct {
		reservoir tosca.Gas
		wantGas   tosca.Gas
	}{
		"reservoir covers the charge": {
			reservoir: sstoreStateCost,
			wantGas:   gas - twoPushesCost - sstoreRegularCost,
		},
		"reservoir covers part of the charge": {
			reservoir: sstoreStateCost / 2,
			wantGas:   gas - twoPushesCost - sstoreRegularCost - sstoreStateCost/2,
		},
		"no reservoir": {
			reservoir: 0,
			wantGas:   gas - twoPushesCost - sstoreRegularCost - sstoreStateCost,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			result, err := runStoringInterpreter(t, gas, test.reservoir, nil)
			if err != nil {
				t.Fatalf("failed to run: %v", err)
			}
			if !result.Success {
				t.Fatalf("execution was not successful")
			}
			if got, want := result.StateGasCharged, sstoreStateCost; got != want {
				t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
			}
			if got, want := result.GasLeft, test.wantGas; got != want {
				t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestStateGas_ChargesCanExhaustRegularGas(t *testing.T) {
	gas := twoPushesCost + sstoreRegularCost + sstoreStateCost - 1

	result, err := runStoringInterpreter(t, gas, 0, nil)
	if err != nil {
		t.Fatalf("failed to run: %v", err)
	}
	if result.Success {
		t.Error("execution should have run out of gas")
	}

	result, err = runStoringInterpreter(t, gas, sstoreStateCost, nil)
	if err != nil {
		t.Fatalf("failed to run: %v", err)
	}
	if !result.Success {
		t.Error("execution should have succeeded")
	}
}

func TestStateGas_RevertRefundsStateGasAndTheGasBorrowedForIt(t *testing.T) {
	const gas = tosca.Gas(200_000)
	const revertCost = 2 * 3 // < the two pushes of the revert

	revert := []byte{
		byte(vm.PUSH1), 0,
		byte(vm.PUSH1), 0,
		byte(vm.REVERT),
	}
	result, err := runStoringInterpreter(t, gas, 0, revert)
	if err != nil {
		t.Fatalf("failed to run: %v", err)
	}
	if result.Success {
		t.Fatal("execution should have reverted")
	}

	if got, want := result.StateGasCharged, tosca.Gas(0); got != want {
		t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
	}
	if got, want := result.GasLeft, gas-twoPushesCost-revertCost-sstoreRegularCost; got != want {
		t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
	}
}

func TestStateGas_ClearingAnAddedSlotRefundsItsCharge(t *testing.T) {
	const gas = tosca.Gas(200_000)
	restore := []byte{
		byte(vm.PUSH1), 0, // < the original value
		byte(vm.PUSH1), 0, // < the slot it is restored in
		byte(vm.SSTORE),
	}
	// Restoring the slot costs a warm access only, and the gas borrowed for
	// the slot is repaid.
	wantGas := gas - 2*twoPushesCost - sstoreRegularCost - 100

	reservoirs := map[string]tosca.Gas{
		"reservoir covers the charge": sstoreStateCost,
		"no reservoir":                0,
	}
	for name, reservoir := range reservoirs {
		t.Run(name, func(t *testing.T) {
			result, err := runStoringInterpreter(t, gas, reservoir, restore)
			if err != nil {
				t.Fatalf("failed to run: %v", err)
			}
			if !result.Success {
				t.Fatalf("execution was not successful")
			}
			if got, want := result.StateGasCharged, tosca.Gas(0); got != want {
				t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
			}
			if got, want := result.GasLeft, wantGas; got != want {
				t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestStateGas_SuccessfulExecutionsReportTheCharge(t *testing.T) {
	for _, status := range []status{statusStopped, statusReturned, statusSelfDestructed} {
		ctxt := getEmptyContext()
		ctxt.chargedStateGas = 100

		result, err := generateResult(status, &ctxt)
		if err != nil {
			t.Fatalf("failed to generate result for status %v: %v", status, err)
		}
		if got, want := result.StateGasCharged, tosca.Gas(100); got != want {
			t.Errorf(
				"unexpected state gas charged for status %v, wanted %d, got %d",
				status, want, got,
			)
		}
	}
}

func TestStateGas_FailedExecutionKeepsTheReservoirButBurnsRegularGas(t *testing.T) {
	ctxt := getEmptyContext()
	ctxt.gas = 42
	ctxt.chargedStateGas = 100
	ctxt.spilledStateGas = 20

	result, err := generateResult(statusFailed, &ctxt)
	if err != nil {
		t.Fatalf("failed to generate result: %v", err)
	}
	if result.Success {
		t.Error("a failed execution must not report success")
	}
	if got, want := result.GasLeft, tosca.Gas(0); got != want {
		t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
	}
	if got, want := result.StateGasCharged, tosca.Gas(0); got != want {
		t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
	}
}

func TestStateGas_ChargeIsTakenFromTheReservoirBeforeRegularGas(t *testing.T) {
	tests := map[string]struct {
		reservoir   tosca.Gas
		gas         tosca.Gas
		charge      tosca.Gas
		wantErr     error
		wantGas     tosca.Gas
		wantLeft    tosca.Gas
		wantSpilled tosca.Gas
	}{
		"covered by the reservoir": {
			reservoir: 100, gas: 50, charge: 60,
			wantGas: 50, wantLeft: 40, wantSpilled: 0,
		},
		"partially covered": {
			reservoir: 100, gas: 50, charge: 130,
			wantGas: 20, wantLeft: 0, wantSpilled: 30,
		},
		"not covered at all": {
			reservoir: 0, gas: 50, charge: 30,
			wantGas: 20, wantLeft: 0, wantSpilled: 30,
		},
		"beyond the available gas": {
			reservoir: 100, gas: 50, charge: 200,
			wantErr: errOutOfGas,
			wantGas: 50, wantLeft: 100, wantSpilled: 0,
		},
		"negative charge": {
			reservoir: 100, gas: 50, charge: -1,
			wantErr: errOutOfGas,
			wantGas: 50, wantLeft: 100, wantSpilled: 0,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.gas = test.gas
			ctxt.stateGas = test.reservoir

			if got, want := ctxt.useStateGas(test.charge), test.wantErr; got != want {
				t.Fatalf("unexpected error, wanted %v, got %v", want, got)
			}
			if got, want := ctxt.gas, test.wantGas; got != want {
				t.Errorf("unexpected gas, wanted %d, got %d", want, got)
			}
			if got, want := ctxt.stateGas, test.wantLeft; got != want {
				t.Errorf("unexpected reservoir, wanted %d, got %d", want, got)
			}
			if got, want := ctxt.spilledStateGas, test.wantSpilled; got != want {
				t.Errorf("unexpected borrowed gas, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestStateGas_RefundRepaysBorrowedGasBeforeRefillingTheReservoir(t *testing.T) {
	ctxt := getEmptyContext()
	ctxt.stateGas = 100

	// A charge of 130 empties the reservoir and borrows the remaining 30.
	ctxt.gas = 30
	if err := ctxt.useStateGas(130); err != nil {
		t.Fatalf("failed to charge state gas: %v", err)
	}

	ctxt.refundStateGas(130)
	if got, want := ctxt.gas, tosca.Gas(30); got != want {
		t.Errorf("borrowed gas was not repaid, wanted %d, got %d", want, got)
	}
	if got, want := ctxt.stateGas, tosca.Gas(100); got != want {
		t.Errorf("reservoir was not refilled, wanted %d, got %d", want, got)
	}
	if got, want := ctxt.spilledStateGas, tosca.Gas(0); got != want {
		t.Errorf("unexpected borrowed gas left, wanted %d, got %d", want, got)
	}
	if got, want := ctxt.chargedStateGas, tosca.Gas(0); got != want {
		t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
	}
}

func TestStateGas_NestedRefundRepaysGasBorrowedByTheCaller(t *testing.T) {
	ctxt := getEmptyContext()
	ctxt.gas = 1_000
	ctxt.spilledStateGas = 200

	ctxt.absorbStateGas(0, -300)

	if got, want := ctxt.gas, tosca.Gas(1_200); got != want {
		t.Errorf("borrowed gas was not repaid, wanted %d, got %d", want, got)
	}
	if got, want := ctxt.stateGas, tosca.Gas(100); got != want {
		t.Errorf("unexpected reservoir, wanted %d, got %d", want, got)
	}
	if got, want := ctxt.spilledStateGas, tosca.Gas(0); got != want {
		t.Errorf("unexpected borrowed gas left, wanted %d, got %d", want, got)
	}
}

func TestStateGas_NestedCallsCarryTheStateDimension(t *testing.T) {
	const (
		gas       = tosca.Gas(100_000)
		reservoir = tosca.Gas(500)
	)

	tests := map[string]struct {
		charged     tosca.Gas
		wantLeft    tosca.Gas
		wantSpilled tosca.Gas
	}{
		"nothing charged":   {charged: 0, wantLeft: reservoir, wantSpilled: 0},
		"partial charge":    {charged: 200, wantLeft: 300, wantSpilled: 0},
		"reservoir used up": {charged: reservoir, wantLeft: 0, wantSpilled: 0},
		"borrowing gas":     {charged: 700, wantLeft: 0, wantSpilled: 200},
		"net refund":        {charged: -100, wantLeft: reservoir + 100, wantSpilled: 0},
	}

	zero, forwarded := *uint256.NewInt(0), *uint256.NewInt(1000)
	ops := map[tosca.CallKind]struct {
		run   func(*context, tosca.CallKind) error
		stack []uint256.Int
		paid  tosca.Gas // < charged before the nested call
	}{
		tosca.Call: {
			run: genericCall,
			// top of stack first: gas, address, value, inOffset, inSize, retOffset, retSize
			stack: []uint256.Int{forwarded, zero, zero, zero, zero, zero, zero},
			paid:  100,
		},
		tosca.Create: {
			run: genericCreate,
			// top of stack first: value, offset, size
			stack: []uint256.Int{zero, zero, zero},
		},
	}

	for kind, op := range ops {
		for name, test := range tests {
			t.Run(kind.String()+"/"+name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				runContext := tosca.NewMockRunContext(ctrl)
				runContext.EXPECT().AccessAccount(gomock.Any()).
					Return(tosca.WarmAccess).AnyTimes()
				runContext.EXPECT().GetCode(gomock.Any()).AnyTimes()
				// An existing destination keeps CREATE from charging for it.
				runContext.EXPECT().GetNonce(gomock.Any()).Return(uint64(1)).AnyTimes()
				runContext.EXPECT().Call(kind, gomock.Any()).DoAndReturn(
					func(_ tosca.CallKind, p tosca.CallParameters) (tosca.CallResult, error) {
						if got, want := p.StateGas, reservoir; got != want {
							t.Errorf("unexpected reservoir, wanted %d, got %d", want, got)
						}
						_, borrowed := tosca.SplitStateGasCharge(p.StateGas, test.charged)
						return tosca.CallResult{
							Success:         true,
							GasLeft:         p.Gas - borrowed,
							StateGasCharged: test.charged,
						}, nil
					})

				ctxt := getEmptyContext()
				ctxt.params.Revision = tosca.R16_Amsterdam
				ctxt.context = runContext
				ctxt.gas = gas
				ctxt.stateGas = reservoir
				ctxt.stack = fillStack(op.stack...)
				defer ReturnStack(ctxt.stack)

				if err := op.run(&ctxt, kind); err != nil {
					t.Fatalf("nested call failed: %v", err)
				}
				// The callee already took the borrowed gas from what it hands back.
				if got, want := ctxt.gas, gas-op.paid-test.wantSpilled; got != want {
					t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
				}
				if got, want := ctxt.chargedStateGas, test.charged; got != want {
					t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
				}
				if got, want := ctxt.stateGas, test.wantLeft; got != want {
					t.Errorf("unexpected reservoir left, wanted %d, got %d", want, got)
				}
				if got, want := ctxt.spilledStateGas, test.wantSpilled; got != want {
					t.Errorf("unexpected borrowed gas, wanted %d, got %d", want, got)
				}
			})
		}
	}
}

// runStoringInterpreter stores 1 in slot 0 and then runs the given code.
func runStoringInterpreter(
	t *testing.T,
	gas, reservoir tosca.Gas,
	then []byte,
) (tosca.Result, error) {
	t.Helper()

	code := append([]byte{
		byte(vm.PUSH1), 1, // < the value to be stored
		byte(vm.PUSH1), 0, // < the slot to store it in
		byte(vm.SSTORE),
	}, then...)

	state := st.NewState(st.NewCode(code))
	defer state.Release()
	state.Revision = tosca.R16_Amsterdam

	parameters := utils.ToVmParameters(state)
	parameters.Gas = gas
	parameters.StateGas = reservoir

	return run(analysis{}, Config{}, parameters)
}
