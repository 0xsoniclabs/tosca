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

// Prices that Amsterdam leaves unchanged.
const (
	coldStorageAccess = 2100
	warmAccess        = 100

	callStipend = 2300
)

// Mirroring the params.*Amsterdam constants of go-ethereum.
const (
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

// gasCosts are the prices that Amsterdam changes, apart from those of SSTORE,
// whose rules list their prices per revision.
type gasCosts struct {
	coldAccountAccess    tosca.Gas
	codeRead             tosca.Gas // on top of the access to the account
	createAccess         tosca.Gas
	accountCreationState tosca.Gas

	callValueTransfer           tosca.Gas // includes the stipend granted to the callee
	callAccountCreation         tosca.Gas // on top of callValueTransfer
	selfDestructAccountCreation tosca.Gas
}

var preAmsterdamGasCosts = gasCosts{
	coldAccountAccess:           2600,
	createAccess:                32000,
	callValueTransfer:           9000,
	callAccountCreation:         25000,
	selfDestructAccountCreation: 25000,
}

var amsterdamGasCosts = gasCosts{
	coldAccountAccess:           coldAccountAccessAmsterdam,
	codeRead:                    warmAccess,
	createAccess:                createAccessAmsterdam,
	accountCreationState:        accountCreationAmsterdam,
	callValueTransfer:           accountWriteAmsterdam + callStipend,
	callAccountCreation:         0, // callValueTransfer already pays for writing the account
	selfDestructAccountCreation: accountWriteAmsterdam,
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
