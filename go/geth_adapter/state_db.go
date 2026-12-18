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
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/ethereum/go-ethereum/common"
	state "github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/stateless"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/types/bal"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
)

// StateDB is a wrapper around the tosca.TransactionContext to implement the vm.StateDB interface.
type StateDB struct {
	context         tosca.TransactionContext
	createdContract *common.Address
	refund          uint64
	snapshots       []snapshot
	beneficiary     *common.Address
}

// snapshot combines the snapshot ID of the underlying transaction context with
// a backup of the StateDB's refund state.
type snapshot struct {
	snapshot tosca.Snapshot
	refund   uint64
}

func NewStateDB(ctx tosca.TransactionContext) *StateDB {
	return &StateDB{context: ctx}
}

func (s *StateDB) GetStateAndCommittedState(address common.Address, key common.Hash) (common.Hash, common.Hash) {
	state := common.Hash(s.context.GetStorage(tosca.Address(address), tosca.Key(key)))
	committedState := common.Hash(s.context.GetCommittedStorage(tosca.Address(address), tosca.Key(key)))
	return state, committedState
}

func (s *StateDB) GetCreatedContract() *common.Address {
	return s.createdContract
}

func (s *StateDB) SetRefund(refund uint64) {
	s.refund = refund
}

func (s *StateDB) GetLogs() []types.Log {
	logs := make([]types.Log, 0)
	for _, log := range s.context.GetLogs() {
		topics := make([]common.Hash, len(log.Topics))
		for i, topic := range log.Topics {
			topics[i] = common.Hash(topic)
		}
		logs = append(logs, types.Log{
			Address: common.Address(log.Address),
			Topics:  topics,
			Data:    log.Data,
		})
	}
	return logs
}

// vm.StateDB interface implementation

func (s *StateDB) CreateAccount(common.Address) {
	// not implemented
}

func (s *StateDB) CreateContract(address common.Address) {
	s.createdContract = &address
	s.context.CreateContract(tosca.Address(address))
}

func (s *StateDB) IsNewContract(address common.Address) bool {
	// geth asks this first in every SELFDESTRUCT that may credit a beneficiary
	// without calling SelfDestruct, so a credit recorded before is stale.
	s.beneficiary = nil
	return s.context.IsNewContract(tosca.Address(address))
}

func (s *StateDB) SubBalance(address common.Address, value *uint256.Int, tracing tracing.BalanceChangeReason) uint256.Int {
	toscaAddress := tosca.Address(address)
	balance := s.context.GetBalance(toscaAddress)
	s.context.SetBalance(toscaAddress, tosca.Sub(balance, tosca.ValueFromUint256(value)))
	return *balance.ToUint256()
}

func (s *StateDB) AddBalance(address common.Address, value *uint256.Int, reason tracing.BalanceChangeReason) uint256.Int {
	toscaAddress := tosca.Address(address)
	balance := s.context.GetBalance(toscaAddress)
	s.context.SetBalance(toscaAddress, tosca.Add(balance, tosca.ValueFromUint256(value)))

	// geth's SelfDestruct does not name the beneficiary, but geth credits it
	// before calling SelfDestruct.
	if reason == tracing.BalanceIncreaseSelfdestruct {
		s.beneficiary = &address
	}
	return *balance.ToUint256()
}

func (s *StateDB) GetBalance(address common.Address) *uint256.Int {
	return s.context.GetBalance(tosca.Address(address)).ToUint256()
}

func (s *StateDB) GetNonce(address common.Address) uint64 {
	return s.context.GetNonce(tosca.Address(address))
}

func (s *StateDB) SetNonce(address common.Address, nonce uint64, _ tracing.NonceChangeReason) {
	s.context.SetNonce(tosca.Address(address), nonce)
}

func (s *StateDB) GetCodeHash(address common.Address) common.Hash {
	return common.Hash(s.context.GetCodeHash(tosca.Address(address)))
}

func (s *StateDB) GetCode(address common.Address) []byte {
	return s.context.GetCode(tosca.Address(address))
}

func (s *StateDB) SetCode(address common.Address, code []byte, _ tracing.CodeChangeReason) []byte {
	oldCode := s.context.GetCode(tosca.Address(address))
	s.context.SetCode(tosca.Address(address), code)
	return oldCode
}

func (s *StateDB) GetCodeSize(address common.Address) int {
	return s.context.GetCodeSize(tosca.Address(address))
}

func (s *StateDB) AddRefund(refund uint64) {
	s.refund += refund
}

func (s *StateDB) SubRefund(refund uint64) {
	s.refund -= refund
}

func (s *StateDB) GetRefund() uint64 {
	return s.refund
}

func (s *StateDB) GetState(address common.Address, key common.Hash) common.Hash {
	return common.Hash(s.context.GetStorage(tosca.Address(address), tosca.Key(key)))
}

func (s *StateDB) SetState(address common.Address, key common.Hash, value common.Hash) common.Hash {
	state := s.context.GetStorage(tosca.Address(address), tosca.Key(key))
	s.context.SetStorage(tosca.Address(address), tosca.Key(key), tosca.Word(value))
	return common.Hash(state)
}

func (s *StateDB) GetTransientState(address common.Address, key common.Hash) common.Hash {
	return common.Hash(s.context.GetTransientStorage(tosca.Address(address), tosca.Key(key)))
}

func (s *StateDB) SetTransientState(address common.Address, key, value common.Hash) {
	s.context.SetTransientStorage(tosca.Address(address), tosca.Key(key), tosca.Word(value))
}

func (s *StateDB) SelfDestruct(address common.Address) {
	// geth credits no beneficiary when an account self-destructs to itself.
	beneficiary := address
	if s.beneficiary != nil {
		beneficiary = *s.beneficiary
		s.beneficiary = nil
	}
	s.context.SelfDestruct(tosca.Address(address), tosca.Address(beneficiary))
}

// HasSelfDestructed should only be used by geth_adapter
func (s *StateDB) HasSelfDestructed(address common.Address) bool {
	return s.context.HasSelfDestructed(tosca.Address(address))
}

func (s *StateDB) Exist(address common.Address) bool {
	return s.context.AccountExists(tosca.Address(address))
}

// Touch records an access to the given account for the block-level access list,
// which is not modeled by Tosca.
func (s *StateDB) Touch(common.Address) {
	// nothing to do
}

func (s *StateDB) Empty(address common.Address) bool {
	return s.context.GetBalance(tosca.Address(address)) == tosca.NewValue(0) &&
		s.context.GetNonce(tosca.Address(address)) == 0 &&
		s.context.GetCodeSize(tosca.Address(address)) == 0
}

// AddressInAccessList should only be used by geth_adapter
func (s *StateDB) AddressInAccessList(address common.Address) bool {
	return s.context.IsAddressInAccessList(tosca.Address(address))
}

// SlotInAccessList should only be used by geth_adapter
func (s *StateDB) SlotInAccessList(address common.Address, slot common.Hash) (addressOk bool, slotOk bool) {
	return s.context.IsSlotInAccessList(tosca.Address(address), tosca.Key(slot))
}

func (s *StateDB) AddAddressToAccessList(address common.Address) {
	s.context.AccessAccount(tosca.Address(address))
}

func (s *StateDB) AddSlotToAccessList(address common.Address, slot common.Hash) {
	s.context.AccessStorage(tosca.Address(address), tosca.Key(slot))
}

func (s *StateDB) Prepare(rules params.Rules, sender, coinbase common.Address, dest *common.Address, precompiles []common.Address, txAccesses types.AccessList) {
	if rules.IsBerlin {
		s.context.AccessAccount(tosca.Address(sender))
		if dest != nil {
			s.context.AccessAccount(tosca.Address(*dest))
		}
		for _, addr := range precompiles {
			s.context.AccessAccount(tosca.Address(addr))
		}
		for _, el := range txAccesses {
			s.context.AccessAccount(tosca.Address(el.Address))
			for _, key := range el.StorageKeys {
				s.context.AccessStorage(tosca.Address(el.Address), tosca.Key(key))
			}
		}

		if rules.IsShanghai {
			s.context.AccessAccount(tosca.Address(coinbase))
		}
	}
}

func (s *StateDB) RevertToSnapshot(snapshot int) {
	if snapshot < 0 || snapshot >= len(s.snapshots) {
		return
	}
	s.context.RestoreSnapshot(s.snapshots[snapshot].snapshot)
	s.refund = s.snapshots[snapshot].refund
}

func (s *StateDB) Snapshot() int {
	id := s.context.CreateSnapshot()
	s.snapshots = append(s.snapshots, snapshot{
		snapshot: tosca.Snapshot(id),
		refund:   s.refund,
	})
	return len(s.snapshots) - 1
}

func (s *StateDB) AddLog(log *types.Log) {
	topics := make([]tosca.Hash, len(log.Topics))
	for i, topic := range log.Topics {
		topics[i] = tosca.Hash(topic)
	}
	toscaLog := tosca.Log{
		Address: tosca.Address(log.Address),
		Topics:  topics,
		Data:    log.Data,
	}
	s.context.EmitLog(tosca.Log(toscaLog))
}

func (s *StateDB) AddPreimage(common.Hash, []byte) {
	panic("not implemented")
}

func (s *StateDB) Witness() *stateless.Witness {
	return nil
}

func (s *StateDB) AccessEvents() *state.AccessEvents {
	panic("not implemented")
}

func (s *StateDB) SetTxContext(common.Hash, int, uint32) {
	panic("not implemented")
}

func (s *StateDB) Finalise(params.Rules) *bal.ConstructionBlockAccessList {
	panic("not implemented")
}
