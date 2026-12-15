// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package gen

import (
	"testing"

	"github.com/0xsoniclabs/tosca/go/tosca"
	"pgregory.net/rand"
)

func TestCallJournalGenerator_CanProduceNonEmptyJournal(t *testing.T) {
	rnd := rand.New(0)
	generator := NewCallJournalGenerator()
	journal, err := generator.Generate(rnd, tosca.R16_Amsterdam)
	if err != nil {
		t.Fatalf("failed to generate journal, err: %v", err)
	}
	if len(journal.Past) != 0 {
		t.Errorf("the generator should not produce past calls")
	}
	if len(journal.Future) != 1 {
		t.Errorf("expected exactly one future call")
	}
}

func TestCallJournalGenerator_ChargesInTheStateDimensionOnlySinceAmsterdam(t *testing.T) {
	rnd := rand.New(0)
	generator := NewCallJournalGenerator()
	seenCharge := false
	for _, revision := range []tosca.Revision{tosca.R15_Osaka, tosca.R16_Amsterdam} {
		for range 10 {
			journal, err := generator.Generate(rnd, revision)
			if err != nil {
				t.Fatalf("failed to generate journal, err: %v", err)
			}
			charged := journal.Future[0].StateGasCharged
			if revision < tosca.R16_Amsterdam && charged != 0 {
				t.Errorf("unexpected state gas charged in %v: %d", revision, charged)
			}
			seenCharge = seenCharge || charged != 0
		}
	}
	if !seenCharge {
		t.Errorf("expected a call charging state gas")
	}
}

func TestCallJournalGenerator_FailedCallsChargeNoStateGas(t *testing.T) {
	rnd := rand.New(0)
	generator := NewCallJournalGenerator()
	seenFailure := false
	for range 20 {
		journal, err := generator.Generate(rnd, tosca.R16_Amsterdam)
		if err != nil {
			t.Fatalf("failed to generate journal, err: %v", err)
		}
		call := journal.Future[0]
		if !call.Success && call.StateGasCharged != 0 {
			t.Errorf("unexpected state gas charged by a failed call: %d", call.StateGasCharged)
		}
		seenFailure = seenFailure || !call.Success
	}
	if !seenFailure {
		t.Errorf("expected a failed call")
	}
}
