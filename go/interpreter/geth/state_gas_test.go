// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package geth

import (
	"testing"

	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/ct/utils"
	"github.com/0xsoniclabs/tosca/go/geth_adapter"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	geth_common "github.com/ethereum/go-ethereum/common"
	geth_vm "github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/params"
	"go.uber.org/mock/gomock"
)

const (
	sstoreRegularCost = tosca.Gas(params.ColdStorageAccessAmsterdam + params.StorageWriteAmsterdam)
	sstoreStateCost   = tosca.Gas(params.StorageCreationSize * params.CostPerStateByte)
	twoPushesCost     = tosca.Gas(2 * 3)
)

func TestGeth_StateGasIsChargedToTheReservoirAndReported(t *testing.T) {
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
			result, err := runStoringInterpreter(t, gas, test.reservoir)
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

			fromReservoir, fromGas := tosca.SplitStateGasCharge(test.reservoir, result.StateGasCharged)
			if got, want := fromReservoir+fromGas, result.StateGasCharged; got != want {
				t.Errorf("split does not add up, wanted %d, got %d", want, got)
			}
			if got, want := fromGas, max(0, sstoreStateCost-test.reservoir); got != want {
				t.Errorf("unexpected fallback to regular gas, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestGeth_StateGasChargesCanExhaustRegularGas(t *testing.T) {
	gas := twoPushesCost + sstoreRegularCost + sstoreStateCost - 1

	result, err := runStoringInterpreter(t, gas, 0)
	if err != nil {
		t.Fatalf("failed to run: %v", err)
	}
	if result.Success {
		t.Error("execution should have run out of gas")
	}

	result, err = runStoringInterpreter(t, gas, sstoreStateCost)
	if err != nil {
		t.Fatalf("failed to run: %v", err)
	}
	if !result.Success {
		t.Error("execution should have succeeded")
	}
}

func runStoringInterpreter(t *testing.T, gas, reservoir tosca.Gas) (tosca.Result, error) {
	t.Helper()

	code := []byte{
		byte(vm.PUSH1), 1, // < the value to be stored
		byte(vm.PUSH1), 0, // < the slot to store it in
		byte(vm.SSTORE),
	}

	state := st.NewState(st.NewCode(code))
	defer state.Release()
	state.Revision = tosca.R16_Amsterdam

	parameters := utils.ToVmParameters(state)
	parameters.Gas = gas
	parameters.StateGas = reservoir

	return run(parameters)
}

func TestCtAdapter_InterceptedCallsCarryTheStateDimension(t *testing.T) {
	const (
		gas       = 1000
		reservoir = 500
	)

	tests := map[string]struct {
		charged     tosca.Gas
		wantState   uint64
		wantSpilled uint64
	}{
		"nothing charged":   {charged: 0, wantState: reservoir, wantSpilled: 0},
		"partial charge":    {charged: 200, wantState: 300, wantSpilled: 0},
		"reservoir used up": {charged: reservoir, wantState: 0, wantSpilled: 0},
		"borrowing gas":     {charged: 700, wantState: 0, wantSpilled: 200},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			context := tosca.NewMockRunContext(ctrl)

			context.EXPECT().Call(tosca.DelegateCall, gomock.Any()).DoAndReturn(
				func(_ tosca.CallKind, parameter tosca.CallParameters) (tosca.CallResult, error) {
					if got, want := parameter.StateGas, tosca.Gas(reservoir); got != want {
						t.Errorf("unexpected reservoir forwarded, wanted %d, got %d", want, got)
					}
					return tosca.CallResult{
						Success:         true,
						GasLeft:         parameter.Gas,
						StateGasCharged: test.charged,
					}, nil
				})

			interceptor := &callInterceptor{
				parameters: tosca.Parameters{Context: context},
				stateDb:    geth_adapter.NewStateDB(context),
			}

			entry := geth_vm.NewGasBudget(gas, reservoir)
			_, left, err := interceptor.DelegateCall(nil, geth_common.Address{}, geth_common.Address{}, nil, entry)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got, want := left.ExecutionGas, uint64(gas); got != want {
				t.Errorf("unexpected regular gas left, wanted %d, got %d", want, got)
			}
			if got, want := left.StateGas, test.wantState; got != want {
				t.Errorf("unexpected reservoir left, wanted %d, got %d", want, got)
			}
			if got, want := left.Spilled, test.wantSpilled; got != want {
				t.Errorf("unexpected borrowed regular gas, wanted %d, got %d", want, got)
			}
			if got, want := left.UsedStateGas, int64(test.charged); got != want {
				t.Errorf("unexpected state gas used, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestGeth_RevertRefundsStateGasAndTheGasBorrowedForIt(t *testing.T) {
	const gas = tosca.Gas(200_000)

	code := []byte{
		byte(vm.PUSH1), 1, // < the value to be stored
		byte(vm.PUSH1), 0, // < the slot to store it in
		byte(vm.SSTORE),
		byte(vm.PUSH1), 0,
		byte(vm.PUSH1), 0,
		byte(vm.REVERT),
	}
	const revertCost = 4 * 3 // < the two pushes of the store and the two of the revert

	state := st.NewState(st.NewCode(code))
	defer state.Release()
	state.Revision = tosca.R16_Amsterdam

	parameters := utils.ToVmParameters(state)
	parameters.Gas = gas

	result, err := run(parameters)
	if err != nil {
		t.Fatalf("failed to run: %v", err)
	}
	if result.Success {
		t.Fatal("execution should have reverted")
	}

	if got, want := result.StateGasCharged, tosca.Gas(0); got != want {
		t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
	}
	if got, want := result.GasLeft, gas-revertCost-sstoreRegularCost; got != want {
		t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
	}
}
