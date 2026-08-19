// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package ct_test

import (
	"testing"

	"pgregory.net/rand"

	. "github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/ct/gen"
	"github.com/0xsoniclabs/tosca/go/ct/spc"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
)

// TestCt_StateGasAccounting runs the instructions charging and refunding in the
// state dimension of EIP-8037 on each side of the reservoir boundaries, and
// checks that the interpreters agree with the specification.
func TestCt_StateGasAccounting(t *testing.T) {
	const (
		self       = 0x10
		target     = 0x42
		createSlot = 64 * 1530
	)
	key, one := NewU256(0), NewU256(1)

	sstore := func(stateGas, gas tosca.Gas) func(*st.State) {
		return func(s *st.State) {
			s.Code = st.NewCode([]byte{byte(vm.SSTORE)})
			s.Stack = st.NewStack(one, key)
			s.StateGas = stateGas
			s.Gas = gas
		}
	}
	clearNewSlot := func(borrowed tosca.Gas) func(*st.State) {
		return func(s *st.State) {
			s.Code = st.NewCode([]byte{byte(vm.SSTORE)})
			s.Stack = st.NewStack(NewU256(0), key)
			s.Storage.SetCurrent(key, one)
			s.Storage.MarkWarm(key)
			s.StateGas = -borrowed
			s.StateGasCharged = borrowed
			s.Gas = 10_000
		}
	}
	call := func(value U256, stateGas tosca.Gas, result st.FutureCall) func(*st.State) {
		return func(s *st.State) {
			s.Code = st.NewCode([]byte{byte(vm.CALL)})
			zero := NewU256(0)
			s.Stack = st.NewStack(zero, zero, zero, zero, value, NewU256(target), NewU256(1000))
			s.Accounts.SetBalance(tosca.Address{self}, NewU256(10))
			s.StateGas = stateGas
			s.StateGasCharged = max(0, -stateGas)
			s.Gas = 300_000
			s.CallJournal.Future = []st.FutureCall{result}
		}
	}
	create := func(stateGas tosca.Gas, result st.FutureCall) func(*st.State) {
		return func(s *st.State) {
			s.Code = st.NewCode([]byte{byte(vm.CREATE)})
			zero := NewU256(0)
			s.Stack = st.NewStack(zero, zero, zero)
			s.StateGas = stateGas
			s.Gas = 500_000
			s.CallJournal.Future = []st.FutureCall{result}
		}
	}
	selfDestruct := func(stateGas tosca.Gas) func(*st.State) {
		return func(s *st.State) {
			s.Code = st.NewCode([]byte{byte(vm.SELFDESTRUCT)})
			s.Stack = st.NewStack(NewU256(target))
			s.Accounts.SetBalance(tosca.Address{self}, NewU256(10))
			s.StateGas = stateGas
			s.Gas = 300_000
		}
	}

	tests := map[string]func(*st.State){
		"sstore_creating_slot_from_reservoir":          sstore(200_000, 50_000),
		"sstore_creating_slot_borrowing_gas":           sstore(1_000, 200_000),
		"sstore_creating_slot_out_of_gas":              sstore(1_000, 20_000),
		"sstore_clearing_new_slot_repays_borrowed_gas": clearNewSlot(2 * createSlot),
		"sstore_clearing_new_slot_refills_reservoir":   clearNewSlot(1_000),

		"call_funding_empty_account_from_reservoir": call(one, 200_000,
			st.FutureCall{Success: true, GasCosts: 100, StateGasCharged: 7_000}),
		"call_funding_empty_account_borrowing_gas": call(one, 50_000,
			st.FutureCall{Success: true, GasCosts: 100, StateGasCharged: 7_000}),
		"call_funding_empty_account_failing": call(one, 50_000,
			st.FutureCall{Success: false, GasCosts: 100}),
		"call_refunding_borrowed_gas": call(NewU256(0), -3_000,
			st.FutureCall{Success: true, GasCosts: 100, StateGasCharged: -5_000}),

		"create_from_reservoir": create(300_000,
			st.FutureCall{Success: true, GasCosts: 100, StateGasCharged: 1_234, CreatedAccount: tosca.Address{0x77}}),
		"create_borrowing_gas_and_failing": create(100_000,
			st.FutureCall{Success: false, GasCosts: 100}),

		"selfdestruct_funding_empty_account_from_reservoir": selfDestruct(200_000),
		"selfdestruct_funding_empty_account_borrowing_gas":  selfDestruct(100_000),
	}

	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			generator := gen.NewStateGenerator()
			generator.SetRevision(tosca.R16_Amsterdam)
			input, err := generator.Generate(rand.New(0))
			if err != nil {
				t.Fatalf("failed to generate state: %v", err)
			}
			input.Status = st.Running
			input.ReadOnly = false
			input.Pc = 0
			input.Memory = st.NewMemory()
			input.Storage = &st.Storage{}
			input.Accounts = st.NewAccounts()
			input.CallContext.AccountAddress = tosca.Address{self}
			input.CallJournal = st.NewCallJournal()
			input.StateGas, input.StateGasCharged = 0, 0
			setup(input)

			rules := spc.Spec.GetRulesFor(input)
			if len(rules) != 1 {
				t.Fatalf("expected exactly one rule for %v, got %d", input, len(rules))
			}
			output := input.Clone()
			rules[0].Effect.Apply(output)

			for name, evm := range evms {
				t.Run(name, func(t *testing.T) {
					res, err := evm.StepN(input.Clone(), 1)
					if err != nil {
						t.Fatalf("failed to run test case: %v", err)
					}
					if !res.Eq(output) {
						t.Errorf("rule %s disagrees with the interpreter", rules[0].Name)
						for _, diff := range output.Diff(res) {
							t.Error(diff)
						}
					}
				})
			}
		})
	}
}
