// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package spc

import (
	"testing"

	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
)

// gasAccounts is the part of a state the state-gas helpers operate on.
type gasAccounts struct {
	gas, reservoir, charged tosca.Gas
}

func (a gasAccounts) toState() *st.State {
	s := st.NewState(st.NewCode(nil))
	s.Gas = a.gas
	s.StateGas = a.reservoir
	s.StateGasCharged = a.charged
	return s
}

func gasAccountsOf(s *st.State) gasAccounts {
	return gasAccounts{s.Gas, s.StateGas, s.StateGasCharged}
}

func TestChargeStateGas(t *testing.T) {
	tests := map[string]struct {
		before gasAccounts
		amount tosca.Gas
		after  gasAccounts
		ok     bool
	}{
		"nothing": {
			before: gasAccounts{gas: 10, reservoir: 5},
			after:  gasAccounts{gas: 10, reservoir: 5},
			ok:     true,
		},
		"covered by the reservoir": {
			before: gasAccounts{gas: 10, reservoir: 5},
			amount: 3,
			after:  gasAccounts{gas: 10, reservoir: 2, charged: 3},
			ok:     true,
		},
		"exhausting the reservoir": {
			before: gasAccounts{gas: 10, reservoir: 5},
			amount: 5,
			after:  gasAccounts{gas: 10, reservoir: 0, charged: 5},
			ok:     true,
		},
		"borrowing regular gas": {
			before: gasAccounts{gas: 10, reservoir: 5, charged: 1},
			amount: 8,
			after:  gasAccounts{gas: 7, reservoir: -3, charged: 9},
			ok:     true,
		},
		"borrowing all regular gas": {
			before: gasAccounts{gas: 10, reservoir: -2, charged: 2},
			amount: 10,
			after:  gasAccounts{gas: 0, reservoir: -12, charged: 12},
			ok:     true,
		},
		"running out of gas": {
			before: gasAccounts{gas: 10, reservoir: 5},
			amount: 16,
			after:  gasAccounts{gas: 10, reservoir: 5},
			ok:     false,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			s := test.before.toState()
			if got := chargeStateGas(s, test.amount); got != test.ok {
				t.Errorf("unexpected result, wanted %t, got %t", test.ok, got)
			}
			if got := gasAccountsOf(s); got != test.after {
				t.Errorf("unexpected gas accounts, wanted %+v, got %+v", test.after, got)
			}
		})
	}
}

func TestRefundStateGas(t *testing.T) {
	tests := map[string]struct {
		before gasAccounts
		amount tosca.Gas
		after  gasAccounts
	}{
		"nothing": {
			before: gasAccounts{gas: 10, reservoir: -5, charged: 5},
			after:  gasAccounts{gas: 10, reservoir: -5, charged: 5},
		},
		"repaying part of the borrowed gas": {
			before: gasAccounts{gas: 10, reservoir: -5, charged: 5},
			amount: 3,
			after:  gasAccounts{gas: 13, reservoir: -2, charged: 2},
		},
		"repaying all borrowed gas and refilling the reservoir": {
			before: gasAccounts{gas: 10, reservoir: -5, charged: 7},
			amount: 7,
			after:  gasAccounts{gas: 15, reservoir: 2},
		},
		"refilling the reservoir": {
			before: gasAccounts{gas: 10, reservoir: 4},
			amount: 3,
			after:  gasAccounts{gas: 10, reservoir: 7, charged: -3},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			s := test.before.toState()
			refundStateGas(s, test.amount)
			if got := gasAccountsOf(s); got != test.after {
				t.Errorf("unexpected gas accounts, wanted %+v, got %+v", test.after, got)
			}
		})
	}
}

func TestRefundStateGas_UndoesCharge(t *testing.T) {
	for _, before := range []gasAccounts{
		{gas: 100, reservoir: 50},
		{gas: 100, reservoir: 5, charged: 3},
		{gas: 100, reservoir: -7, charged: 7},
	} {
		for _, amount := range []tosca.Gas{0, 5, 50, 60} {
			s := before.toState()
			if !chargeStateGas(s, amount) {
				t.Fatalf("failed to charge %d from %+v", amount, before)
			}
			refundStateGas(s, amount)
			if got := gasAccountsOf(s); got != before {
				t.Errorf("refunding a charge of %d did not restore %+v, got %+v", amount, before, got)
			}
		}
	}
}

func TestAbsorbStateGas(t *testing.T) {
	tests := map[string]struct {
		stateGas, charged, wantStateGas, wantRepaid tosca.Gas
	}{
		"charge covered by reservoir": {stateGas: 100, charged: 30, wantStateGas: 70},
		"charge borrowing gas":        {stateGas: 100, charged: 130, wantStateGas: -30},
		"charge while borrowing":      {stateGas: -20, charged: 30, wantStateGas: -50},
		"refund refilling reservoir":  {stateGas: 100, charged: -30, wantStateGas: 130},
		"refund repaying borrowed":    {stateGas: -50, charged: -30, wantStateGas: -20, wantRepaid: 30},
		"refund repaying and filling": {stateGas: -20, charged: -30, wantStateGas: 10, wantRepaid: 20},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			state := st.NewState(st.NewCode([]byte{}))
			state.Gas = 1000
			state.StateGas = test.stateGas
			state.StateGasCharged = 5

			absorbStateGas(state, test.charged)

			if want, got := test.wantStateGas, state.StateGas; want != got {
				t.Errorf("unexpected state gas, wanted %d, got %d", want, got)
			}
			if want, got := 5+test.charged, state.StateGasCharged; want != got {
				t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
			}
			if want, got := 1000+test.wantRepaid, state.Gas; want != got {
				t.Errorf("unexpected gas, wanted %d, got %d", want, got)
			}
		})
	}
}
