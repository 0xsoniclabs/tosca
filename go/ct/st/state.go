// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package st

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	. "github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
)

// MaxGasUsedByCt is an upper bound for gas, this limit is required since
// evmc defines a signed type for gas.
// Limiting gas also solves issue 293 regarding out of memory failures,
// discussed here: https://github.com/0xsoniclabs/tosca/issues/293
// The costs for buying memory in an EVM instance is defined by
//
//	C(W) = W^2/512 + 3*W
//
// where W is the number of 32-byte words to be allocated. A common
// issue encountered in implementations is that the W^2 term is not
// guarded against overflows, causing resulting costs to be far too low.
// This, in turn, would allow operations with overflowing memory requirements
// to trigger memory expansions for low gas costs that would exceed real
// world memory capacities.
// Such overflows happen whenever more than MaxMemoryExpansionSize
// words of memory are to be allocated. To be able to detect those in the CT,
// there must be sufficient Gas provided to cover the 3*W term in the gas cost
// equation, assuming that the W^2/512 will overflow to a near zero value.
// Thus,
//
//	3 * 0x1FFFFFFFE0 =  3 * 137_438_953_440 =  412_316_860_320
//
// which we rounded up to 500*10^9 as defined below. This amount of gas allows
// for the allocation of up to ~450MB of memory in a correct implementation, which
// is far beyond any real-world budget but acceptable for a test environment.
const MaxGasUsedByCt = 500_000_000_000

// MaxDataSize is the maximum length of the call data vector generated for a test state. While
// the maximum size is not limited in a real-world setup, larger inputs are not expected to trigger
// additional issues in EVM implementations (with the exception of resource issues). Thus, this
// limit was chosen to avoid excessive overhead during the generation of states, their execution
// and their comparison.
const MaxDataSize = 1024

////////////////////////////////////////////////////////////

type StatusCode int

const (
	Running        StatusCode = iota // still running
	Stopped                          // stopped execution successfully
	Reverted                         // finished with revert signal
	Failed                           // failed (for any reason)
	NumStatusCodes                   // not an actual status
)

type SelfDestructEntry struct {
	account     tosca.Address
	beneficiary tosca.Address
}

func NewSelfDestructEntry(account tosca.Address, beneficiary tosca.Address) SelfDestructEntry {
	return SelfDestructEntry{account, beneficiary}
}

func (s StatusCode) String() string {
	switch s {
	case Running:
		return "running"
	case Stopped:
		return "stopped"
	case Reverted:
		return "reverted"
	case Failed:
		return "failed"
	default:
		return fmt.Sprintf("StatusCode(%d)", s)
	}
}

func (s StatusCode) MarshalJSON() ([]byte, error) {
	statusString := s.String()
	reg := regexp.MustCompile(`StatusCode\([0-9]+\)`)
	if reg.MatchString(statusString) {
		return nil, &json.UnsupportedValueError{}
	}
	return json.Marshal(statusString)
}

func (s *StatusCode) UnmarshalJSON(data []byte) error {
	var statusString string
	err := json.Unmarshal(data, &statusString)
	if err != nil {
		return err
	}
	var status StatusCode

	switch statusString {
	case "running":
		status = Running
	case "stopped":
		status = Stopped
	case "reverted":
		status = Reverted
	case "failed":
		status = Failed
	default:
		return &json.InvalidUnmarshalError{}
	}

	*s = status
	return nil
}

////////////////////////////////////////////////////////////

// Releaser interface for object recycling
type Releaser interface {
	Release()
}

////////////////////////////////////////////////////////////

// State represents an EVM's execution state.
type State struct {
	Status                StatusCode
	Revision              tosca.Revision
	ReadOnly              bool
	Pc                    uint16
	Gas                   tosca.Gas
	GasRefund             tosca.Gas
	StateGas              tosca.Gas // < the state-gas reservoir, or if negative, the Gas borrowed for state-gas charges
	StateGasCharged       tosca.Gas // < net, so it may be negative
	Code                  *Code
	Stack                 *Stack
	Memory                *Memory
	Storage               *Storage
	TransientStorage      *TransientStorage
	Accounts              *Accounts
	Logs                  *Logs
	CallContext           CallContext
	CallJournal           *CallJournal
	BlockContext          BlockContext
	CallData              Bytes
	LastCallReturnData    Bytes
	ReturnData            Bytes
	IsNewContract         bool
	HasSelfDestructed     bool
	SelfDestructedJournal []SelfDestructEntry
	RecentBlockHashes     ImmutableHashArray
	TransactionContext    *TransactionContext
}

// NewState creates a new State instance with the given code.
func NewState(code *Code) *State {
	return &State{
		Status:                Running,
		Revision:              tosca.R07_Istanbul,
		Code:                  code,
		Stack:                 &Stack{},
		Memory:                NewMemory(),
		Storage:               &Storage{},
		TransientStorage:      &TransientStorage{},
		Accounts:              NewAccounts(),
		Logs:                  NewLogs(),
		CallJournal:           NewCallJournal(),
		CallData:              Bytes{},
		LastCallReturnData:    Bytes{},
		SelfDestructedJournal: []SelfDestructEntry{},
		RecentBlockHashes:     ImmutableHashArray{},
		TransactionContext:    NewTransactionContext(),
	}
}

// Release releases all member objects to be recycled.
func (s *State) Release() {
	s.Stack.Release()
	s.Stack = nil
}

func (s *State) Clone() *State {
	clone := &State{}
	clone.Code = s.Code.Clone()
	clone.Status = s.Status
	clone.Revision = s.Revision
	clone.ReadOnly = s.ReadOnly
	clone.Pc = s.Pc
	clone.Gas = s.Gas
	clone.GasRefund = s.GasRefund
	clone.StateGas = s.StateGas
	clone.StateGasCharged = s.StateGasCharged
	clone.Stack = s.Stack.Clone()
	clone.Memory = s.Memory.Clone()
	clone.Storage = s.Storage.Clone()
	clone.TransientStorage = s.TransientStorage.Clone()
	clone.Accounts = s.Accounts.Clone()
	clone.Logs = s.Logs.Clone()
	clone.CallContext = s.CallContext
	clone.CallJournal = s.CallJournal.Clone()
	clone.BlockContext = s.BlockContext
	clone.CallData = s.CallData
	clone.LastCallReturnData = s.LastCallReturnData
	clone.ReturnData = s.ReturnData
	clone.IsNewContract = s.IsNewContract
	clone.HasSelfDestructed = s.HasSelfDestructed
	clone.SelfDestructedJournal = slices.Clone(s.SelfDestructedJournal)
	clone.RecentBlockHashes = s.RecentBlockHashes
	clone.TransactionContext = s.TransactionContext.Clone()
	return clone
}

func (s *State) Eq(other *State) bool {
	if s == other {
		return true
	}

	if s.Status != other.Status {
		return false
	}

	// All failure states are considered equal.
	if s.Status == Failed && other.Status == Failed {
		return true
	}

	// Check public observable state properties first.
	equivalent := true &&
		s.Code.Eq(other.Code) &&
		s.Revision == other.Revision &&
		s.ReadOnly == other.ReadOnly &&
		s.Gas == other.Gas &&
		s.GasRefund == other.GasRefund &&
		s.StateGas == other.StateGas &&
		s.StateGasCharged == other.StateGasCharged &&
		s.CallContext == other.CallContext &&
		s.CallJournal.Equal(other.CallJournal) &&
		s.BlockContext == other.BlockContext &&
		s.CallData == other.CallData &&
		s.Storage.Eq(other.Storage) &&
		s.TransientStorage.Eq(other.TransientStorage) &&
		s.Accounts.Eq(other.Accounts) &&
		s.Logs.Eq(other.Logs) &&
		s.IsNewContract == other.IsNewContract &&
		s.HasSelfDestructed == other.HasSelfDestructed &&
		slices.Equal(s.SelfDestructedJournal, other.SelfDestructedJournal) &&
		s.RecentBlockHashes.Equal(other.RecentBlockHashes) &&
		s.TransactionContext.Eq(other.TransactionContext)

	// For terminal states, internal state can be ignored, but the result is important.
	if s.Status != Running {
		return equivalent &&
			s.ReturnData == other.ReturnData
	}

	// All PC beyond the end of the code are equal, as all PCs in this range
	// point to the STOP instruction.
	size := uint16(s.Code.Length())
	equivalentPc := s.Pc == other.Pc || (s.Pc >= size && other.Pc >= size)

	// If the state is running, internal state is relevant, but the result can be ignored.
	return equivalent &&
		equivalentPc &&
		s.Stack.Eq(other.Stack) &&
		s.Memory.Eq(other.Memory) &&
		s.LastCallReturnData == other.LastCallReturnData
}

const dataCutoffLength = 20
const stackCutOffLength = 5

func (s *State) String() string {
	builder := strings.Builder{}

	write := func(pattern string, args ...any) {
		fmt.Fprintf(&builder, pattern, args...)
	}

	write("{\n")
	write("\tStatus: %v\n", s.Status)
	write("\tRevision: %v\n", s.Revision)
	write("\tRead only mode: %t\n", s.ReadOnly)
	write("\tPc: %d (0x%04x)\n", s.Pc, s.Pc)
	if !s.Code.IsCode(int(s.Pc)) {
		write("\t    (points to data)\n")
	} else if s.Pc < uint16(len(s.Code.code)) {
		write("\t    (operation: %v)\n", vm.OpCode(s.Code.code[s.Pc]))
	} else {
		write("\t    (out of bounds)\n")
	}
	write("\tGas: %d\n", s.Gas)
	write("\tGas refund: %d\n", s.GasRefund)
	write("\tState gas: %d (charged: %d)\n", s.StateGas, s.StateGasCharged)
	if len(s.Code.code) > dataCutoffLength {
		write("\tCode: %x... (size: %d)\n", s.Code.code[:dataCutoffLength], len(s.Code.code))
	} else {
		write("\tCode: %v\n", s.Code)
	}
	write("\tStack size: %d\n", s.Stack.Size())
	for i := 0; i < s.Stack.Size() && i < stackCutOffLength; i++ {
		write("\t    %d: %v\n", i, s.Stack.Get(i))
	}
	if s.Stack.Size() > stackCutOffLength {
		write("\t    ...\n")
	}
	write("\tMemory size: %d\n", s.Memory.Size())
	write("\tStorage.Current:\n")
	for k, v := range s.Storage.current {
		write("\t    [%v]=%v\n", k, v)
	}
	write("\tStorage.Original:\n")
	for k, v := range s.Storage.original {
		write("\t    [%v]=%v\n", k, v)
	}
	write("\tStorage.Warm:\n")
	for k := range s.Storage.warm {
		write("\t    [%v]\n", k)
	}
	write("\tTransient Storage:\n")
	for k, v := range s.TransientStorage.storage {
		write("\t    [%v]=%v\n", k, v)
	}
	write("%s", s.Accounts.String())
	write("\tLogs:\n")
	for entryId, entry := range s.Logs.Entries {
		write("\t    entry %02d:\n", entryId)
		for topicId, topic := range entry.Topics {
			write("\t        topic %02d: %v\n", topicId, topic)
		}
		write("\t        data: %x\n", entry.Data)
	}
	write("\t%v", s.CallContext.String())
	write("\t%v", s.BlockContext.String())
	write("\t%v", s.TransactionContext.String())

	write("\tPast Calls:\n")
	for i, cur := range s.CallJournal.Past {
		write("\t\tCall %d:\n", i)
		write("\t\t\tKind:      %v\n", cur.Kind)
		write("\t\t\tRecipient: %v\n", cur.Recipient)
		write("\t\t\tSender:    %v\n", cur.Sender)
		write("\t\t\tInput:     %v\n", cur.Input)
		write("\t\t\tValue:     %v\n", cur.Value)
		write("\t\t\tGas:       %v\n", cur.Gas)
		write("\t\t\tStateGas:  %v\n", cur.StateGas)
	}

	write("\tFuture Calls:\n")
	for i, cur := range s.CallJournal.Future {
		write("\t\tCall %d:\n", i)
		write("\t\t\tSuccess:  %t\n", cur.Success)
		write("\t\t\tOutput:   %v\n", cur.Output)
		write("\t\t\tGasCosts: %v\n", cur.GasCosts)
		write("\t\t\tStateGasCharged: %v\n", cur.StateGasCharged)
	}

	for entryId, entry := range s.Logs.Entries {
		write("\t    entry %02d:\n", entryId)
		for topicId, topic := range entry.Topics {
			write("\t        topic %02d: %v\n", topicId, topic)
		}
		write("\t        data: %x\n", entry.Data)
	}

	if s.CallData.Length() > dataCutoffLength {
		write("\tCallData: %x... (size: %d)\n", s.CallData.Get(0, dataCutoffLength), s.CallData.Length())
	} else {
		write("\tCallData: %x\n", s.CallData)
	}

	if s.LastCallReturnData.Length() > dataCutoffLength {
		write("\tLastCallReturnData: %x... (size: %d)\n", s.LastCallReturnData.Get(0, dataCutoffLength), s.LastCallReturnData.Length())
	} else {
		write("\tLastCallReturnData: %x\n", s.LastCallReturnData)
	}

	if s.ReturnData.Length() > dataCutoffLength {
		write("\tReturnData: %x... (size: %d)\n", s.ReturnData.Get(0, dataCutoffLength), s.ReturnData.Length())
	} else {
		write("\tReturnData: %x\n", s.ReturnData)
	}

	write("\tIsNewContract: %v\n", s.IsNewContract)
	write("\tHasSelfDestructed: %v\n", s.HasSelfDestructed)
	write("\tSelfDestructedJournal: %v\n", s.SelfDestructedJournal)

	// only print if next instruction is blockhash and the top of the stack is a valid uint64
	if s.Code != nil && s.Code.Length() > int(s.Pc) && s.Stack != nil && s.Stack.Size() > 0 {
		offset := s.Stack.stack[s.Stack.Size()-1]
		if s.Code.IsCode(int(s.Pc)) && vm.OpCode(s.Code.code[s.Pc]) == vm.BLOCKHASH &&
			offset.IsUint64() && offset.Uint64() < 256 {
			write("\tHash of block %d: %#x\n", s.BlockContext.BlockNumber-offset.Uint64(), s.RecentBlockHashes.Get(offset.Uint64()))
		}
	}

	write("}")
	return builder.String()
}

func (s *State) Diff(o *State) []string {
	res := []string{}

	if s.Status != o.Status {
		res = append(res, fmt.Sprintf("Different status: %v vs %v", s.Status, o.Status))
	}

	if s.Revision != o.Revision {
		res = append(res, fmt.Sprintf("Different revision: %v vs %v", s.Revision, o.Revision))
	}

	if s.ReadOnly != o.ReadOnly {
		res = append(res, fmt.Sprintf("Different read only mode: %t vs %t", s.ReadOnly, o.ReadOnly))
	}

	if s.Pc != o.Pc {
		res = append(res, fmt.Sprintf("Different pc: %v vs %v", s.Pc, o.Pc))
	}

	if s.Gas != o.Gas {
		res = append(res, fmt.Sprintf("Different gas: %v vs %v (diff: %d)", s.Gas, o.Gas, o.Gas-s.Gas))
	}

	if s.GasRefund != o.GasRefund {
		res = append(res, fmt.Sprintf("Different gas refund: %v vs %v", s.GasRefund, o.GasRefund))
	}

	if s.StateGas != o.StateGas {
		res = append(res, fmt.Sprintf("Different state gas: %v vs %v (diff: %d)", s.StateGas, o.StateGas, o.StateGas-s.StateGas))
	}

	if s.StateGasCharged != o.StateGasCharged {
		res = append(res, fmt.Sprintf("Different state gas charged: %v vs %v (diff: %d)", s.StateGasCharged, o.StateGasCharged, o.StateGasCharged-s.StateGasCharged))
	}

	if !s.Code.Eq(o.Code) {
		res = append(res, s.Code.Diff(o.Code)...)
	}

	if !s.Stack.Eq(o.Stack) {
		res = append(res, s.Stack.Diff(o.Stack)...)
	}

	if !s.Memory.Eq(o.Memory) {
		res = append(res, s.Memory.Diff(o.Memory)...)
	}

	if !s.Storage.Eq(o.Storage) {
		res = append(res, s.Storage.Diff(o.Storage)...)
	}

	if !s.TransientStorage.Eq(o.TransientStorage) {
		res = append(res, s.TransientStorage.Diff(o.TransientStorage)...)
	}

	if !s.Accounts.Eq(o.Accounts) {
		res = append(res, s.Accounts.Diff(o.Accounts)...)
	}

	if !s.Logs.Eq(o.Logs) {
		res = append(res, s.Logs.Diff(o.Logs)...)
	}

	if s.CallContext != o.CallContext {
		res = append(res, s.CallContext.Diff(&o.CallContext)...)
	}

	if !s.CallJournal.Equal(o.CallJournal) {
		res = append(res, s.CallJournal.Diff(o.CallJournal)...)
	}

	if s.BlockContext != o.BlockContext {
		res = append(res, s.BlockContext.Diff(&o.BlockContext)...)
	}

	if !s.TransactionContext.Eq(o.TransactionContext) {
		res = append(res, s.TransactionContext.Diff(o.TransactionContext)...)
	}

	if s.CallData != o.CallData {
		res = append(res, fmt.Sprintf("Different call data: %x vs %x", s.CallData, o.CallData))
	}

	if s.LastCallReturnData != o.LastCallReturnData {
		res = append(res, fmt.Sprintf("Different last call return data: %x vs %x.", s.LastCallReturnData, o.LastCallReturnData))
	}

	if (s.Status == Stopped || s.Status == Reverted) && s.ReturnData != o.ReturnData {
		res = append(res, fmt.Sprintf("Different return data: %x vs %x", s.ReturnData, o.ReturnData))
	}

	if s.IsNewContract != o.IsNewContract {
		res = append(res, fmt.Sprintf("Different is-new-contract: %v vs %v ", s.IsNewContract, o.IsNewContract))
	}

	if s.HasSelfDestructed != o.HasSelfDestructed {
		res = append(res, fmt.Sprintf("Different has-self-destructed: %v vs %v ", s.HasSelfDestructed, o.HasSelfDestructed))
	}

	if !slices.Equal(s.SelfDestructedJournal, o.SelfDestructedJournal) {
		if len(s.SelfDestructedJournal) != len(o.SelfDestructedJournal) {
			res = append(res, fmt.Sprintf("Different has-self-destructed journal length: %v vs %v",
				len(s.SelfDestructedJournal), len(o.SelfDestructedJournal)))
		} else {
			for index, entry1 := range s.SelfDestructedJournal {
				entry2 := o.SelfDestructedJournal[index]
				if entry1 != entry2 {
					res = append(res, fmt.Sprintf("Different has-self-destructed journal entry:\n\t(%v, %v)\n\tvs\n\t(%v, %v)",
						entry1.account, entry1.beneficiary, entry2.account, entry2.beneficiary))
				}
			}
		}
	}

	if !s.RecentBlockHashes.Equal(o.RecentBlockHashes) {
		for i := range 256 {
			want := s.RecentBlockHashes.Get(uint64(i))
			got := o.RecentBlockHashes.Get(uint64(i))
			if want != got {
				res = append(res, fmt.Sprintf("Different block hash at index %d: %x vs %x", i, want, got))
			}
		}
	}

	return res
}
