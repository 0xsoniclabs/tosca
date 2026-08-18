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

const (
	coldAccountAccessBerlin = 2600
	coldStorageAccess       = 2100
	warmAccess              = 100

	callStipend = 2300

	// Mirroring the params.*Amsterdam constants of go-ethereum.
	coldAccountAccessAmsterdam  = 3000
	accountWriteAmsterdam       = 9000
	storageWriteAmsterdam       = 10000
	storageClearRefundAmsterdam = 11616
	createAccessAmsterdam       = 12000

	// State gas, priced per byte of the state entry created.
	costPerStateByteAmsterdam = 1530
	accountCreationAmsterdam  = 120 * costPerStateByteAmsterdam
	storageCreationAmsterdam  = 64 * costPerStateByteAmsterdam
)

// revisionRange is an inclusive range of revisions.
type revisionRange struct {
	first, last tosca.Revision
}

func (r revisionRange) name() string {
	return strings.ToLower(r.first.String())
}

// repricedRevisionRanges splits the revisions from first onwards into ranges
// that share one set of the prices below.
func repricedRevisionRanges(first tosca.Revision) []revisionRange {
	return []revisionRange{
		{first, tosca.R15_Osaka},
		{tosca.R16_Amsterdam, NewestSupportedRevision},
	}
}

func coldAccountAccessCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return coldAccountAccessAmsterdam
	}
	return coldAccountAccessBerlin
}

// codeReadCost is what EXTCODESIZE and EXTCODECOPY pay for reading the code,
// on top of the access to the account.
func codeReadCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return warmAccess
	}
	return 0
}

// callValueTransferCost includes the stipend granted to the callee.
func callValueTransferCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return accountWriteAmsterdam + callStipend
	}
	return 9000
}

func accountCreationStateCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return accountCreationAmsterdam
	}
	return 0
}

// callAccountCreationCost is zero where callValueTransferCost already pays for
// writing the funded account.
func callAccountCreationCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return 0
	}
	return 25000
}

// selfDestructAccountCreationCost pays for writing the funded account, which a
// SELFDESTRUCT has no value transfer cost to cover.
func selfDestructAccountCreationCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return accountWriteAmsterdam
	}
	return 25000
}

func createAccessCost(revision tosca.Revision) tosca.Gas {
	if revision >= tosca.R16_Amsterdam {
		return createAccessAmsterdam
	}
	return 32000
}
