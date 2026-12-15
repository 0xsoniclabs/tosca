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
	"github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"pgregory.net/rand"
)

type CallJournalGenerator struct {
}

func NewCallJournalGenerator() *CallJournalGenerator {
	return &CallJournalGenerator{}
}

func (*CallJournalGenerator) Generate(rnd *rand.Rand, revision tosca.Revision) (*st.CallJournal, error) {
	journal := st.NewCallJournal()

	success := rnd.Int31n(2) == 1

	// A failed call rolls back its state changes and with them its charge.
	stateGasCharged := tosca.Gas(0)
	if success && revision >= tosca.R16_Amsterdam {
		stateGasCharged = tosca.Gas(rnd.Int63n(2*st.MaxGasUsedByCt+1)) - st.MaxGasUsedByCt
	}

	// One future call is enough for any single instruction.
	journal.Future = append(journal.Future, st.FutureCall{
		Success:         success,
		Output:          common.RandomBytes(rnd, 2000),
		GasCosts:        tosca.Gas(rnd.Int63()),
		GasRefund:       tosca.Gas(rnd.Int63()),
		StateGasCharged: stateGasCharged,
		CreatedAccount:  common.RandomAddress(rnd),
	})

	return journal, nil
}

func (*CallJournalGenerator) Clone() *CallJournalGenerator {
	return &CallJournalGenerator{}
}

func (*CallJournalGenerator) Restore(*CallJournalGenerator) {
}

func (*CallJournalGenerator) String() string {
	return "{}"
}
