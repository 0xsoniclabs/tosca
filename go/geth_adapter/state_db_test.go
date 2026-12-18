// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package geth_adapter

import (
	"testing"

	"github.com/0xsoniclabs/tosca/go/tosca"
	common "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestStateDB_implementsVmStateDBInterface(t *testing.T) {
	var _ vm.StateDB = &StateDB{}
}

func TestStateDB_RefundSnapshots_RecoversProperRefund(t *testing.T) {
	require := require.New(t)
	ctrl := gomock.NewController(t)
	context := tosca.NewMockTransactionContext(ctrl)

	context.EXPECT().CreateSnapshot().Return(tosca.Snapshot(12)).AnyTimes()
	context.EXPECT().RestoreSnapshot(tosca.Snapshot(12)).AnyTimes()

	db := StateDB{context: context}

	require.Equal(uint64(0), db.GetRefund())
	s1 := db.Snapshot()

	db.AddRefund(10)
	require.Equal(uint64(10), db.GetRefund())
	s2 := db.Snapshot()

	db.SubRefund(3)
	require.Equal(uint64(7), db.GetRefund())
	s3 := db.Snapshot()

	db.AddRefund(5)
	require.Equal(uint64(12), db.GetRefund())

	db.RevertToSnapshot(s3)
	require.Equal(uint64(7), db.GetRefund())

	db.RevertToSnapshot(s2)
	require.Equal(uint64(10), db.GetRefund())

	db.RevertToSnapshot(s1)
	require.Equal(uint64(0), db.GetRefund())
}

func TestStateDB_RevertToSnapshot_InvalidSnapshot_IsIgnored(t *testing.T) {
	tests := map[string]int{
		"negative": -1,
		"invalid":  0,
	}

	for name, snapshot := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			context := tosca.NewMockTransactionContext(ctrl)

			db := StateDB{context: context}
			db.RevertToSnapshot(snapshot)
		})
	}
}

func TestStateDB_SelfDestructPassesOnTheCreditedBeneficiary(t *testing.T) {
	self := common.Address{0x1}
	other := common.Address{0x2}

	tests := map[string]struct {
		credit      func(db *StateDB)
		beneficiary common.Address
	}{
		"other account": {
			credit: func(db *StateDB) {
				db.AddBalance(other, uint256.NewInt(1), tracing.BalanceIncreaseSelfdestruct)
			},
			beneficiary: other,
		},
		"zero address": {
			credit: func(db *StateDB) {
				db.AddBalance(common.Address{}, uint256.NewInt(1), tracing.BalanceIncreaseSelfdestruct)
			},
			beneficiary: common.Address{},
		},
		"self": {
			credit:      func(db *StateDB) {},
			beneficiary: self,
		},
		"other account credited by a transfer": {
			credit: func(db *StateDB) {
				db.AddBalance(other, uint256.NewInt(1), tracing.BalanceChangeTransfer)
			},
			beneficiary: self,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			context := tosca.NewMockTransactionContext(ctrl)
			context.EXPECT().GetBalance(gomock.Any()).AnyTimes()
			context.EXPECT().SetBalance(gomock.Any(), gomock.Any()).AnyTimes()
			context.EXPECT().SelfDestruct(tosca.Address(self), tosca.Address(test.beneficiary))

			db := NewStateDB(context)
			test.credit(db)
			db.SelfDestruct(self)
		})
	}
}

func TestStateDB_SelfDestructConsumesTheCreditedBeneficiary(t *testing.T) {
	first := common.Address{0x1}
	second := common.Address{0x2}
	beneficiary := common.Address{0x3}

	ctrl := gomock.NewController(t)
	context := tosca.NewMockTransactionContext(ctrl)
	context.EXPECT().GetBalance(gomock.Any()).AnyTimes()
	context.EXPECT().SetBalance(gomock.Any(), gomock.Any()).AnyTimes()
	gomock.InOrder(
		context.EXPECT().SelfDestruct(tosca.Address(first), tosca.Address(beneficiary)),
		context.EXPECT().SelfDestruct(tosca.Address(second), tosca.Address(second)),
	)

	db := NewStateDB(context)
	db.AddBalance(beneficiary, uint256.NewInt(1), tracing.BalanceIncreaseSelfdestruct)
	db.SelfDestruct(first)
	db.SelfDestruct(second)
}

func TestStateDB_SelfDestructIgnoresTheCreditOfAnExistingContractsSelfDestruct(t *testing.T) {
	existing := common.Address{0x1}
	firstNew := common.Address{0x2}
	secondNew := common.Address{0x3}
	beneficiary := common.Address{0x4}
	balance := uint256.NewInt(1)

	ctrl := gomock.NewController(t)
	context := tosca.NewMockTransactionContext(ctrl)
	context.EXPECT().GetBalance(gomock.Any()).AnyTimes()
	context.EXPECT().SetBalance(gomock.Any(), gomock.Any()).AnyTimes()
	context.EXPECT().IsNewContract(gomock.Any()).AnyTimes()
	gomock.InOrder(
		context.EXPECT().SelfDestruct(tosca.Address(firstNew), tosca.Address(firstNew)),
		context.EXPECT().SelfDestruct(tosca.Address(secondNew), tosca.Address(beneficiary)),
	)

	db := NewStateDB(context)

	db.IsNewContract(existing)
	db.SubBalance(existing, balance, tracing.BalanceDecreaseSelfdestruct)
	db.AddBalance(beneficiary, balance, tracing.BalanceIncreaseSelfdestruct)

	db.IsNewContract(firstNew)
	db.SubBalance(firstNew, balance, tracing.BalanceDecreaseSelfdestruct)
	db.SelfDestruct(firstNew)

	db.IsNewContract(secondNew)
	db.AddBalance(beneficiary, balance, tracing.BalanceIncreaseSelfdestruct)
	db.SubBalance(secondNew, balance, tracing.BalanceDecreaseSelfdestruct)
	db.SelfDestruct(secondNew)
}

func TestStateDB_GetStateAndCommittedStateReturnsOriginalAndCurrentState(t *testing.T) {
	ctrl := gomock.NewController(t)
	context := tosca.NewMockTransactionContext(ctrl)

	address := tosca.Address{0x1}
	key := tosca.Key{0x2}
	original := tosca.Word{0x3}
	current := tosca.Word{0x4}

	context.EXPECT().GetStorage(address, key).Return(original)
	context.EXPECT().GetCommittedStorage(address, key).Return(current)
	stateDB := NewStateDB(context)

	state, committed := stateDB.GetStateAndCommittedState(common.Address(address), common.Hash(key))
	require.Equal(t, original, tosca.Word(state))
	require.Equal(t, current, tosca.Word(committed))
}

func TestStateDB_FunctionsNotAccessingTheContext(t *testing.T) {
	tests := map[string]func(*StateDB){
		"CreateAccount":      func(db *StateDB) { db.CreateAccount(common.Address{1}) },
		"Touch":              func(db *StateDB) { db.Touch(common.Address{1}) },
		"Witness":            func(db *StateDB) { db.Witness() },
		"GetCreatedContract": func(db *StateDB) { db.GetCreatedContract() },
		"SetRefund":          func(db *StateDB) { db.SetRefund(1) },
		"AddRefund":          func(db *StateDB) { db.AddRefund(1) },
		"SubRefund":          func(db *StateDB) { db.SubRefund(0) },
		"GetRefund":          func(db *StateDB) { db.GetRefund() },
	}

	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			call(NewStateDB(tosca.NewMockTransactionContext(ctrl)))
		})
	}
}

func TestStateDB_UnimplementedFunctionsPanic(t *testing.T) {
	tests := map[string]func(*StateDB){
		"AddPreimage":  func(db *StateDB) { db.AddPreimage(common.Hash{}, nil) },
		"AccessEvents": func(db *StateDB) { db.AccessEvents() },
		"SetTxContext": func(db *StateDB) { db.SetTxContext(common.Hash{}, 0, 0) },
		"Finalise":     func(db *StateDB) { db.Finalise(params.Rules{}) },
	}

	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			db := NewStateDB(tosca.NewMockTransactionContext(ctrl))
			require.PanicsWithValue(t, "not implemented", func() { call(db) })
		})
	}
}
