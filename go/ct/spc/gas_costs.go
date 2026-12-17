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
	"strings"

	. "github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/tosca"
)

// Prices shared by all revisions that distinguish cold and warm accesses.
const (
	coldStorageAccess = 2100
	warmAccess        = 100

	callStipend = 2300
)

// gasCosts are the prices that Amsterdam changes.
type gasCosts struct {
	coldAccountAccess tosca.Gas
	codeRead          tosca.Gas // on top of the access to the account
	createAccess      tosca.Gas

	callValueTransfer           tosca.Gas // includes the stipend granted to the callee
	callAccountCreation         tosca.Gas // on top of callValueTransfer
	selfDestructAccountCreation tosca.Gas

	// Only set for Amsterdam, the SSTORE rules of older revisions list their
	// prices themselves.
	storageWrite       tosca.Gas
	storageClearRefund tosca.Gas

	// State gas, which is only charged since Amsterdam.
	accountCreationState tosca.Gas
	storageCreationState tosca.Gas
}

var preAmsterdamGasCosts = gasCosts{
	coldAccountAccess:           2600,
	createAccess:                32000,
	callValueTransfer:           9000,
	callAccountCreation:         25000,
	selfDestructAccountCreation: 25000,
}

// amsterdamGasCosts mirrors the params.*Amsterdam constants of go-ethereum.
var amsterdamGasCosts = gasCosts{
	coldAccountAccess:           3000,
	codeRead:                    warmAccess,
	createAccess:                12000,
	callValueTransfer:           9000 + callStipend,
	callAccountCreation:         0, // callValueTransfer already pays for writing the account
	selfDestructAccountCreation: 9000,
	storageWrite:                10000,
	storageClearRefund:          11616,
	accountCreationState:        120 * 1530, // bytes * cost per byte
	storageCreationState:        64 * 1530,
}

func gasCostsOf(revision tosca.Revision) gasCosts {
	if revision >= tosca.R16_Amsterdam {
		return amsterdamGasCosts
	}
	return preAmsterdamGasCosts
}

// revisionRange is an inclusive range of revisions.
type revisionRange struct {
	first, last tosca.Revision
}

func (r revisionRange) name() string {
	return strings.ToLower(r.first.String())
}

// repricedRevisionRanges splits the revisions from first onwards into ranges
// that share one set of gasCosts.
func repricedRevisionRanges(first tosca.Revision) []revisionRange {
	return []revisionRange{
		{first, tosca.R15_Osaka},
		{tosca.R16_Amsterdam, NewestSupportedRevision},
	}
}

func coldAccountAccessCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).coldAccountAccess
}

// codeReadCost is what EXTCODESIZE and EXTCODECOPY pay for reading the code,
// on top of the access to the account.
func codeReadCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).codeRead
}

// callValueTransferCost includes the stipend granted to the callee.
func callValueTransferCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).callValueTransfer
}

func accountCreationStateCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).accountCreationState
}

// callAccountCreationCost is zero where callValueTransferCost already pays for
// writing the funded account.
func callAccountCreationCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).callAccountCreation
}

// selfDestructAccountCreationCost pays for writing the funded account, which a
// SELFDESTRUCT has no value transfer cost to cover.
func selfDestructAccountCreationCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).selfDestructAccountCreation
}

func createAccessCost(revision tosca.Revision) tosca.Gas {
	return gasCostsOf(revision).createAccess
}
