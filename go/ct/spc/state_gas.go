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
	. "github.com/0xsoniclabs/tosca/go/ct/rlz"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
)

// chargeStateGas takes amount from the reservoir and borrows what it lacks from
// regular gas. If regular gas does not cover that, s is left unchanged.
func chargeStateGas(s *st.State, amount tosca.Gas) bool {
	borrowed := max(0, amount-max(0, s.StateGas))
	if s.Gas < borrowed {
		return false
	}
	s.Gas -= borrowed
	s.StateGas -= amount
	s.StateGasCharged += amount
	return true
}

// refundStateGas repays borrowed gas first and refills the reservoir with the
// rest.
func refundStateGas(s *st.State, amount tosca.Gas) {
	s.Gas += min(amount, max(0, -s.StateGas))
	s.StateGas += amount
	s.StateGasCharged -= amount
}

// absorbStateGas applies the net state-gas charge of a nested call that was
// handed the whole reservoir. The call paid itself for what the reservoir
// lacked, so a net charge borrows no gas here.
func absorbStateGas(s *st.State, charged tosca.Gas) {
	if charged < 0 {
		refundStateGas(s, -charged)
		return
	}
	s.StateGas -= charged
	s.StateGasCharged += charged
}

type reservoirCase struct {
	nameSuffix string
	conditions []Condition
}

// reservoirCases splits a rule at the reservoir boundary of its state-gas
// charge, or else of its refund, so that test cases cover both sides.
func reservoirCases(charge, refund tosca.Gas) []reservoirCase {
	switch {
	case charge > 0:
		return []reservoirCase{
			{"_reservoir_covers", []Condition{Ge(StateGas(), charge)}},
			{"_reservoir_short", []Condition{Lt(StateGas(), charge)}},
		}
	case refund > 0:
		return []reservoirCase{
			{"_repays_borrowed_gas", []Condition{Le(StateGas(), -refund)}},
			{"_refills_reservoir", []Condition{Gt(StateGas(), -refund)}},
		}
	}
	return []reservoirCase{{}}
}
