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
	"fmt"
	"testing"

	"github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/ct/gen"
	"github.com/0xsoniclabs/tosca/go/ct/rlz"
	"github.com/0xsoniclabs/tosca/go/ct/spc"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/ct/utils"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	geth_common "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"pgregory.net/rand"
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

	return (&gethVm{}).Run(parameters)
}

func TestCtAdapter_NestedCallsHandleTheReservoirAsSpecified(t *testing.T) {
	ops := []vm.OpCode{vm.CALL, vm.CALLCODE, vm.DELEGATECALL, vm.STATICCALL, vm.CREATE, vm.CREATE2}
	results := map[string]st.FutureCall{
		"failure":      {GasCosts: 1000},
		"charge":       {Success: true, GasCosts: 1000, StateGasCharged: 300},
		"small refund": {Success: true, GasCosts: 1000, StateGasCharged: -50},
		"large refund": {Success: true, GasCosts: 1000, StateGasCharged: -300},
	}

	for _, op := range ops {
		condition := rlz.And(
			rlz.IsRevision(tosca.R16_Amsterdam),
			rlz.Eq(rlz.Status(), st.Running),
			rlz.Eq(rlz.Op(rlz.Pc()), op),
			rlz.Eq(rlz.ReadOnly(), false),
		)
		for i := range 7 {
			param := common.NewU256(0)
			if i == 0 && op != vm.CREATE && op != vm.CREATE2 {
				param = common.NewU256(10_000) // < the gas forwarded by a call
			}
			condition = rlz.And(condition, rlz.Eq(rlz.Param(i), param))
		}

		for _, stateGas := range []tosca.Gas{-100, 0, 100} {
			for name, result := range results {
				t.Run(fmt.Sprintf("%v/stateGas=%d/%s", op, stateGas, name), func(t *testing.T) {
					generator := gen.NewStateGenerator()
					condition.Restrict(generator)
					state, err := generator.Generate(rand.New(0))
					if err != nil {
						t.Fatalf("failed to generate a constrained state: %v", err)
					}
					defer state.Release()
					state.Gas = 100_000
					state.StateGas = stateGas
					state.StateGasCharged = 500
					state.CallJournal.Future = []st.FutureCall{result}
					if op == vm.CREATE || op == vm.CREATE2 {
						// An existing destination is not charged for its account creation.
						sender := geth_common.Address(state.CallContext.AccountAddress)
						destination := crypto.CreateAddress(sender, 0)
						if op == vm.CREATE2 {
							destination = crypto.CreateAddress2(sender, [32]byte{}, crypto.Keccak256(nil))
						}
						state.Accounts.SetBalance(tosca.Address(destination), common.NewU256(1))
					}

					rules := spc.Spec.GetRulesFor(state)
					if len(rules) == 0 {
						t.Fatalf("no rule matches the generated state")
					}
					want := state.Clone()
					defer want.Release()
					rules[0].Effect.Apply(want)
					if len(want.CallJournal.Past) != 1 {
						t.Fatalf("rule %v made no nested call", rules[0].Name)
					}

					got, err := NewConformanceTestingTarget().StepN(state.Clone(), 1)
					if err != nil {
						t.Fatalf("failed to step: %v", err)
					}
					defer got.Release()
					if !want.Eq(got) {
						t.Errorf("geth deviates from rule %v: %v", rules[0].Name, want.Diff(got))
					}
				})
			}
		}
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
	parameters.StateGas = sstoreStateCost / 2

	result, err := (&gethVm{}).Run(parameters)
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
