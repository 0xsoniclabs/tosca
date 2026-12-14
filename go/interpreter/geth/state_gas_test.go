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
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	"github.com/ethereum/go-ethereum/params"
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
