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

//go:generate mockgen -source specification.go -destination specification_mock.go -package spc

import (
	"fmt"
	"slices"
	"strings"

	. "github.com/0xsoniclabs/tosca/go/ct/common"
	. "github.com/0xsoniclabs/tosca/go/ct/rlz"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	"golang.org/x/crypto/sha3"
	"golang.org/x/exp/constraints"
)

// Specification defines the interface for handling specifications.
type Specification interface {
	// GetRules provides access to all rules within the specification.
	GetRules() []Rule

	// GetRulesFor gives you all rules that apply to the given State (i.e. where
	// the rule's Condition holds).
	GetRulesFor(*st.State) []Rule
}

var Spec = func() Specification {
	return NewSpecificationMap(getAllRules()...)
}()

// instruction holds the basic information for the 4 basic rules
// these are not enough gas, stack overflow, stack underflow, and a regular behavior case
type instruction struct {
	op            vm.OpCode
	staticGas     tosca.Gas
	pops          int
	maxStackReach int // the deepest stack element the effect may reach, if an immediate operand decides it
	pushes        int
	conditions    []Condition // conditions for the regular case
	parameters    []Parameter // parameters for the regular case
	effect        Effect      // effect for the regular case
	name          string
}

////////////////////////////////////////////////////////////

func boolToU256(value bool) U256 {
	if value {
		return NewU256(1)
	}
	return NewU256(0)
}

func getAllRules() []Rule {
	rules := []Rule{}

	// --- Terminal States ---

	rules = append(rules, []Rule{
		{
			Name:      "stopped_is_end",
			Condition: And(AnyKnownRevision(), Eq(Status(), st.Stopped)),
			Effect:    NoEffect(),
		},

		{
			Name:      "reverted_is_end",
			Condition: And(AnyKnownRevision(), Eq(Status(), st.Reverted)),
			Effect:    NoEffect(),
		},

		{
			Name:      "failed_is_end",
			Condition: And(AnyKnownRevision(), Eq(Status(), st.Failed)),
			Effect:    NoEffect(),
		},

		{
			Name:      "pc_on_data_is_ignored",
			Condition: And(AnyKnownRevision(), IsData(Pc())),
			Effect:    NoEffect(),
		},
	}...)

	// --- Invalid Instructions ---

	for i := range 256 {
		op := vm.OpCode(i)
		if !vm.IsValid(op) {
			rules = append(rules, Rule{
				Name: fmt.Sprintf("%v_invalid", op),
				Condition: And(
					Eq(Status(), st.Running),
					Eq(Op(Pc()), op),
					IsCode(Pc()),
					AnyKnownRevision(),
				),
				Effect: FailEffect(),
			})
		}
	}

	// --- Error States ---

	rules = append(rules, []Rule{
		{
			Name:      "unknown_revision_is_end",
			Condition: IsRevision(R99_UnknownNextRevision),
			Effect:    FailEffect(),
		},
	}...)

	// --- STOP ---

	rules = append(rules, Rule{
		Name: "stop_terminates_interpreter",
		Condition: And(
			AnyKnownRevision(),
			Eq(Status(), st.Running),
			Eq(Op(Pc()), vm.STOP),
		),
		Effect: Change(func(s *st.State) {
			s.Status = st.Stopped
			s.ReturnData = Bytes{}
			s.Pc++
		}),
	})

	// --- Arithmetic ---

	rules = append(rules, binaryOp(vm.ADD, 3, func(a, b U256) U256 {
		return a.Add(b)
	})...)

	rules = append(rules, binaryOp(vm.MUL, 5, func(a, b U256) U256 {
		return a.Mul(b)
	})...)

	rules = append(rules, binaryOp(vm.SUB, 3, func(a, b U256) U256 {
		return a.Sub(b)
	})...)

	rules = append(rules, binaryOp(vm.DIV, 5, func(a, b U256) U256 {
		return a.Div(b)
	})...)

	rules = append(rules, binaryOp(vm.SDIV, 5, func(a, b U256) U256 {
		return a.SDiv(b)
	})...)

	rules = append(rules, binaryOp(vm.MOD, 5, func(a, b U256) U256 {
		return a.Mod(b)
	})...)

	rules = append(rules, binaryOp(vm.SMOD, 5, func(a, b U256) U256 {
		return a.SMod(b)
	})...)

	rules = append(rules, trinaryOp(vm.ADDMOD, 8, func(a, b, n U256) U256 {
		return a.AddMod(b, n)
	})...)

	rules = append(rules, trinaryOp(vm.MULMOD, 8, func(a, b, n U256) U256 {
		return a.MulMod(b, n)
	})...)

	rules = append(rules, binaryOpWithDynamicCost(vm.EXP, 10, func(a, e U256) U256 {
		return a.Exp(e)
	}, func(a, e U256) tosca.Gas {
		const gasFactor = tosca.Gas(50)
		expBytes := e.Bytes32be()
		for i := range 32 {
			if expBytes[i] != 0 {
				return gasFactor * tosca.Gas(32-i)
			}
		}
		return 0
	})...)

	rules = append(rules, binaryOp(vm.SIGNEXTEND, 5, func(b, x U256) U256 {
		return x.SignExtend(b)
	})...)

	rules = append(rules, binaryOp(vm.LT, 3, func(a, b U256) U256 {
		return boolToU256(a.Lt(b))
	})...)

	rules = append(rules, binaryOp(vm.GT, 3, func(a, b U256) U256 {
		return boolToU256(a.Gt(b))
	})...)

	rules = append(rules, binaryOp(vm.SLT, 3, func(a, b U256) U256 {
		return boolToU256(a.Slt(b))
	})...)

	rules = append(rules, binaryOp(vm.SGT, 3, func(a, b U256) U256 {
		return boolToU256(a.Sgt(b))
	})...)

	rules = append(rules, binaryOp(vm.EQ, 3, func(a, b U256) U256 {
		return boolToU256(a.Eq(b))
	})...)

	rules = append(rules, unaryOp(vm.ISZERO, 3, func(a U256) U256 {
		return boolToU256(a.IsZero())
	})...)

	rules = append(rules, binaryOp(vm.AND, 3, func(a, b U256) U256 {
		return a.And(b)
	})...)

	rules = append(rules, binaryOp(vm.OR, 3, func(a, b U256) U256 {
		return a.Or(b)
	})...)

	rules = append(rules, binaryOp(vm.XOR, 3, func(a, b U256) U256 {
		return a.Xor(b)
	})...)

	rules = append(rules, unaryOp(vm.NOT, 3, func(a U256) U256 {
		return a.Not()
	})...)

	rules = append(rules, binaryOp(vm.BYTE, 3, func(i, x U256) U256 {
		if i.Gt(NewU256(31)) {
			return NewU256(0)
		}
		return NewU256(uint64(x.Bytes32be()[i.Uint64()]))
	})...)

	rules = append(rules, binaryOp(vm.SHL, 3, func(shift, value U256) U256 {
		return value.Shl(shift)
	})...)

	rules = append(rules, binaryOp(vm.SHR, 3, func(shift, value U256) U256 {
		return value.Shr(shift)
	})...)

	rules = append(rules, binaryOp(vm.SAR, 3, func(shift, value U256) U256 {
		return value.Srsh(shift)
	})...)

	// --- CLZ ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CLZ,
		staticGas: 5,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R15_Osaka, NewestSupportedRevision),
		},
		parameters: []Parameter{
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			x := s.Stack.Pop()
			s.Stack.Push(NewU256(256 - uint64(x.BitLen())))
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.CLZ, staticGas: 5, pops: 1, pushes: 1},
		tosca.R07_Istanbul, tosca.R14_Prague,
	)...)

	// --- SHA3 ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.SHA3,
		staticGas: 30,
		pops:      2,
		pushes:    1,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			SizeParameter{},
		},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			memExpCost, offset, size := s.Memory.ExpansionCosts(offsetU256, sizeU256)
			if s.Gas < memExpCost {
				s.Status = st.Failed
				return
			}
			s.Gas -= memExpCost

			wordCost := tosca.Gas(6 * tosca.SizeInWords(size))
			if s.Gas < wordCost {
				s.Status = st.Failed
				return
			}
			s.Gas -= wordCost

			hash := s.Memory.Hash(offset, size)
			s.Stack.Push(NewU256FromBytes(hash[:]...))
		}),
	})...)

	// --- BALANCE ---

	// cold
	for _, revisions := range repricedRevisionRanges(tosca.R09_Berlin) {
		rules = append(rules, rulesFor(instruction{
			op:        vm.BALANCE,
			staticGas: 0 + gasCostsOf(revisions.first).coldAccountAccess, // dynamic cost for cold address
			pops:      1,
			pushes:    1,
			conditions: []Condition{
				RevisionBounds(revisions.first, revisions.last),
				IsAddressCold(Param(0)),
			},
			parameters: []Parameter{
				AddressParameter{},
			},
			effect: Change(func(s *st.State) {
				address := NewAddress(s.Stack.Pop())
				s.Stack.Push(s.Accounts.GetBalance(address))
				s.Accounts.MarkWarm(address)
			}),
			name: "_cold_" + revisions.name(),
		})...)
	}

	// warm
	rules = append(rules, rulesFor(instruction{
		op:        vm.BALANCE,
		staticGas: 0 + warmAccess, // dynamic cost for warm address
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R09_Berlin, NewestSupportedRevision),
			IsAddressWarm(Param(0)),
		},
		parameters: []Parameter{
			AddressParameter{},
		},
		effect: Change(func(s *st.State) {
			address := NewAddress(s.Stack.Pop())
			s.Stack.Push(s.Accounts.GetBalance(address))
		}),
		name: "_warm",
	})...)

	// pre Berlin
	rules = append(rules, rulesFor(instruction{
		op:        vm.BALANCE,
		staticGas: 700,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			IsRevision(tosca.R07_Istanbul),
		},
		parameters: []Parameter{
			AddressParameter{},
		},
		effect: Change(func(s *st.State) {
			address := NewAddress(s.Stack.Pop())
			s.Stack.Push(s.Accounts.GetBalance(address))
		}),
		name: "_preBerlin",
	})...)

	// --- MLOAD ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.MLOAD,
		staticGas: 3,
		pops:      1,
		pushes:    1,
		parameters: []Parameter{
			MemoryOffsetParameter{},
		},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()

			cost, offset, _ := s.Memory.ExpansionCosts(offsetU256, NewU256(32))
			if s.Gas < cost {
				s.Status = st.Failed
				return
			}
			s.Gas -= cost

			value := NewU256FromBytes(s.Memory.Read(offset, 32)...)
			s.Stack.Push(value)
		}),
	})...)

	// --- MSTORE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.MSTORE,
		staticGas: 3,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			value := s.Stack.Pop()

			cost, offset, _ := s.Memory.ExpansionCosts(offsetU256, NewU256(32))
			if s.Gas < cost {
				s.Status = st.Failed
				return
			}
			s.Gas -= cost

			bytes := value.Bytes32be()
			s.Memory.Write(bytes[:], offset)
		}),
	})...)

	// --- MSTORE8 ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.MSTORE8,
		staticGas: 3,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			value := s.Stack.Pop()

			cost, offset, _ := s.Memory.ExpansionCosts(offsetU256, NewU256(1))
			if s.Gas < cost {
				s.Status = st.Failed
				return
			}
			s.Gas -= cost

			s.Memory.Write([]byte{value.Bytes32be()[31]}, offset)

		}),
	})...)

	// --- SLOAD ---

	// cold
	rules = append(rules, rulesFor(instruction{
		op:        vm.SLOAD,
		staticGas: coldStorageAccess,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R09_Berlin, NewestSupportedRevision),
			IsStorageCold(Param(0)),
		},
		parameters: []Parameter{
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			key := s.Stack.Pop()
			s.Stack.Push(s.Storage.GetCurrent(key))
			s.Storage.MarkWarm(key)
		}),
		name: "_cold",
	})...)

	// warm
	rules = append(rules, rulesFor(instruction{
		op:        vm.SLOAD,
		staticGas: warmAccess,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R09_Berlin, NewestSupportedRevision),
			IsStorageWarm(Param(0)),
		},
		parameters: []Parameter{
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			key := s.Stack.Pop()
			s.Stack.Push(s.Storage.GetCurrent(key))
		}),
		name: "_warm",
	})...)

	// pre_berlin
	rules = append(rules, rulesFor(instruction{
		op:        vm.SLOAD,
		staticGas: 800,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			IsRevision(tosca.R07_Istanbul),
		},
		parameters: []Parameter{
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			key := s.Stack.Pop()
			s.Stack.Push(s.Storage.GetCurrent(key))
		}),
		name: "_pre_berlin",
	})...)

	// --- SSTORE ---

	sstoreRules := []sstoreOpParams{
		{revision: tosca.R07_Istanbul, config: tosca.StorageAssigned, gasCost: 800},
		{revision: tosca.R07_Istanbul, config: tosca.StorageAdded, gasCost: 20000},
		{revision: tosca.R07_Istanbul, config: tosca.StorageAddedDeleted, gasCost: 800, gasRefund: 19200},
		{revision: tosca.R07_Istanbul, config: tosca.StorageDeletedRestored, gasCost: 800, gasRefund: -10800},
		{revision: tosca.R07_Istanbul, config: tosca.StorageDeletedAdded, gasCost: 800, gasRefund: -15000},
		{revision: tosca.R07_Istanbul, config: tosca.StorageDeleted, gasCost: 5000, gasRefund: 15000},
		{revision: tosca.R07_Istanbul, config: tosca.StorageModified, gasCost: 5000},
		{revision: tosca.R07_Istanbul, config: tosca.StorageModifiedDeleted, gasCost: 800, gasRefund: 15000},
		{revision: tosca.R07_Istanbul, config: tosca.StorageModifiedRestored, gasCost: 800, gasRefund: 4200},

		// Certain storage configurations imply warm access. Not all
		// combinations are possible; invalid ones are marked below.

		{revision: tosca.R09_Berlin, warm: false, config: tosca.StorageAssigned, gasCost: 2200}, // valid for 0 -> 0 -> 0 or X -> X -> X
		{revision: tosca.R09_Berlin, warm: false, config: tosca.StorageAdded, gasCost: 22100},
		// {revision: tosca.R09_Berlin, warm: false, config: tosca.StorageAddedDeleted, gasCost: 2200, gasRefund: 19900},     // invalid
		// {revision: tosca.R09_Berlin, warm: false, config: tosca.StorageDeletedRestored, gasCost: 2200, gasRefund: -12200}, // invalid
		// {revision: tosca.R09_Berlin, warm: false, config: tosca.StorageDeletedAdded, gasCost: 2200, gasRefund: -15000},    // invalid
		{revision: tosca.R09_Berlin, warm: false, config: tosca.StorageDeleted, gasCost: 5000, gasRefund: 15000},
		{revision: tosca.R09_Berlin, warm: false, config: tosca.StorageModified, gasCost: 5000},
		// {revision: tosca.R09_Berlin, warm: false, config: tosca.StorageModifiedDeleted, gasCost: 2200, gasRefund: 15000}, // invalid
		// {revision: tosca.R09_Berlin, warm: false, config: tosca.StorageModifiedRestored, gasCost: 2200, gasRefund: 2800}, // invalid

		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageAssigned, gasCost: 100},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageAdded, gasCost: 20000},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageAddedDeleted, gasCost: 100, gasRefund: 19900},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageDeletedRestored, gasCost: 100, gasRefund: -12200},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageDeletedAdded, gasCost: 100, gasRefund: -15000},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageDeleted, gasCost: 2900, gasRefund: 15000},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageModified, gasCost: 2900},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageModifiedDeleted, gasCost: 100, gasRefund: 15000},
		{revision: tosca.R09_Berlin, warm: true, config: tosca.StorageModifiedRestored, gasCost: 100, gasRefund: 2800},
	}

	for rev := tosca.R10_London; rev <= tosca.R15_Osaka; rev++ {
		// Certain storage configurations imply warm access. Not all
		// combinations are possible; invalid ones are marked below.
		sstoreRules = append(sstoreRules, []sstoreOpParams{
			{revision: rev, warm: false, config: tosca.StorageAssigned, gasCost: 2200}, // valid for 0 -> 0 -> 0 or X -> X -> X
			{revision: rev, warm: false, config: tosca.StorageAdded, gasCost: 22100},
			// {revision: rev, warm: false, config: tosca.StorageAddedDeleted, gasCost: 2200, gasRefund: 19900},  // invalid
			// {revision: rev, warm: false, config: tosca.StorageDeletedRestored, gasCost: 2200, gasRefund: -2000}, // invalid
			// {revision: rev, warm: false, config: tosca.StorageDeletedAdded, gasCost: 2200, gasRefund: -4800},  // invalid
			{revision: rev, warm: false, config: tosca.StorageDeleted, gasCost: 5000, gasRefund: 4800},
			{revision: rev, warm: false, config: tosca.StorageModified, gasCost: 5000},
			// {revision: rev, warm: false, config: tosca.StorageModifiedDeleted, gasCost: 2200, gasRefund: 4800},  // invalid
			// {revision: rev, warm: false, config: tosca.StorageModifiedRestored, gasCost: 2200, gasRefund: 2800}, // invalid

			{revision: rev, warm: true, config: tosca.StorageAssigned, gasCost: 100},
			{revision: rev, warm: true, config: tosca.StorageAdded, gasCost: 20000},
			{revision: rev, warm: true, config: tosca.StorageAddedDeleted, gasCost: 100, gasRefund: 19900},
			{revision: rev, warm: true, config: tosca.StorageDeletedRestored, gasCost: 100, gasRefund: -2000},
			{revision: rev, warm: true, config: tosca.StorageDeletedAdded, gasCost: 100, gasRefund: -4800},
			{revision: rev, warm: true, config: tosca.StorageDeleted, gasCost: 2900, gasRefund: 4800},
			{revision: rev, warm: true, config: tosca.StorageModified, gasCost: 2900},
			{revision: rev, warm: true, config: tosca.StorageModifiedDeleted, gasCost: 100, gasRefund: 4800},
			{revision: rev, warm: true, config: tosca.StorageModifiedRestored, gasCost: 100, gasRefund: 2800},
		}...)
	}

	// A write is charged on top of the access. Creating a slot also charges
	// state gas, which clearing the slot again refunds.
	for rev := tosca.R16_Amsterdam; rev <= NewestSupportedRevision; rev++ {
		const (
			cold        = tosca.Gas(coldStorageAccess)
			warm        = tosca.Gas(warmAccess)
			write       = tosca.Gas(storageWriteAmsterdam)
			createSlot  = tosca.Gas(storageCreationAmsterdam)
			clearRefund = tosca.Gas(storageClearRefundAmsterdam)
		)
		sstoreRules = append(sstoreRules, []sstoreOpParams{
			// A slot whose current value differs from its original one is warm.
			{revision: rev, warm: false, config: tosca.StorageAssigned, gasCost: cold}, // valid for 0 -> 0 -> 0 or X -> X -> X
			{revision: rev, warm: false, config: tosca.StorageAdded, gasCost: cold + write, stateCost: createSlot},
			{revision: rev, warm: false, config: tosca.StorageDeleted, gasCost: cold + write, gasRefund: clearRefund},
			{revision: rev, warm: false, config: tosca.StorageModified, gasCost: cold + write},

			{revision: rev, warm: true, config: tosca.StorageAssigned, gasCost: warm},
			{revision: rev, warm: true, config: tosca.StorageAdded, gasCost: warm + write, stateCost: createSlot},
			{revision: rev, warm: true, config: tosca.StorageAddedDeleted, gasCost: warm, gasRefund: write, stateRefund: createSlot},
			{revision: rev, warm: true, config: tosca.StorageDeletedRestored, gasCost: warm, gasRefund: write - clearRefund},
			{revision: rev, warm: true, config: tosca.StorageDeletedAdded, gasCost: warm, gasRefund: -clearRefund},
			{revision: rev, warm: true, config: tosca.StorageDeleted, gasCost: warm + write, gasRefund: clearRefund},
			{revision: rev, warm: true, config: tosca.StorageModified, gasCost: warm + write},
			{revision: rev, warm: true, config: tosca.StorageModifiedDeleted, gasCost: warm, gasRefund: clearRefund},
			{revision: rev, warm: true, config: tosca.StorageModifiedRestored, gasCost: warm, gasRefund: write},
		}...)
	}

	for _, params := range sstoreRules {
		rules = append(rules, sstoreOpRegular(params)...)
		rules = append(rules, sstoreOpReadOnlyMode(params)...)
	}

	rules = append(rules, tooLittleGas(instruction{op: vm.SSTORE, staticGas: 2300, name: "_EIP2200"})...)
	rules = append(rules, tooFewElements(instruction{op: vm.SSTORE, staticGas: 2, pops: 2})...)

	// --- JUMP ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.JUMP,
		staticGas: 8,
		pops:      1,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
		},
		conditions: []Condition{
			IsCode(Param(0)),
			Eq(Op(Param(0)), vm.JUMPDEST),
		},
		effect: Change(func(s *st.State) {
			target := s.Stack.Pop()
			s.Pc = uint16(target.Uint64())
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		name:      "_to_data",
		op:        vm.JUMP,
		staticGas: 8,
		pops:      1,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
		},
		conditions: []Condition{
			AnyKnownRevision(),
			Eq(Status(), st.Running),
			Eq(Op(Pc()), vm.JUMP),
			IsData(Param(0)),
		},
		effect: FailEffect(),
	})...)

	rules = append(rules, rulesFor(instruction{
		name:      "_to_invalid_destination",
		op:        vm.JUMP,
		staticGas: 8,
		pops:      1,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
		},
		conditions: []Condition{
			AnyKnownRevision(),
			Eq(Status(), st.Running),
			Eq(Op(Pc()), vm.JUMP),
			IsCode(Param(0)),
			Ne(Op(Param(0)), vm.JUMPDEST),
		},
		effect: FailEffect(),
	})...)

	// --- JUMPI ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.JUMPI,
		staticGas: 10,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
			NumericParameter{},
		},
		conditions: []Condition{
			IsCode(Param(0)),
			Eq(Op(Param(0)), vm.JUMPDEST),
			Ne(Param(1), NewU256(0)),
		},
		effect: Change(func(s *st.State) {
			target := s.Stack.Pop()
			s.Stack.Pop()
			s.Pc = uint16(target.Uint64())
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		name:      "_jump_not_taken",
		op:        vm.JUMPI,
		staticGas: 10,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
			NumericParameter{},
		},
		conditions: []Condition{
			Eq(Param(1), NewU256(0)),
		},
		effect: Change(func(s *st.State) {
			s.Stack.Pop()
			s.Stack.Pop()
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		name:      "_jump_to_data",
		op:        vm.JUMPI,
		staticGas: 10,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
			NumericParameter{},
		},
		conditions: []Condition{
			IsData(Param(0)),
			Ne(Param(1), NewU256(0)),
		},
		effect: FailEffect(),
	})...)

	rules = append(rules, rulesFor(instruction{
		name:      "_jump_to_invalid_destination",
		op:        vm.JUMPI,
		staticGas: 10,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			JumpTargetParameter{},
			NumericParameter{},
		},
		conditions: []Condition{
			Ne(Param(1), NewU256(0)),
			IsCode(Param(0)),
			Ne(Op(Param(0)), vm.JUMPDEST),
		},
		effect: FailEffect(),
	})...)

	// --- PC ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.PC,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(uint64(s.Pc) - 1))
		}),
	})...)

	// --- MSIZE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.MSIZE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(uint64(s.Memory.Size())))
		}),
	})...)

	// --- GAS ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.GAS,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(uint64(s.Gas)))
		}),
	})...)

	// --- JUMPDEST ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.JUMPDEST,
		staticGas: 1,
		pops:      0,
		pushes:    0,
		effect:    NoEffect(),
	})...)

	// --- TLOAD ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.TLOAD,
		staticGas: 100,
		pops:      1,
		pushes:    1,
		parameters: []Parameter{
			StorageAccessKeyParameter{},
		},
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
			BindTransientStorageToNonZero(Param(0)),
		},
		effect: Change(func(s *st.State) {
			key := s.Stack.Pop()
			value := s.TransientStorage.Get(key)
			s.Stack.Push(value)
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		op:        vm.TLOAD,
		staticGas: 100,
		pops:      1,
		pushes:    1,
		parameters: []Parameter{
			StorageAccessKeyParameter{},
		},
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
			BindTransientStorageToZero(Param(0)),
		},
		effect: Change(func(s *st.State) {
			s.Stack.Pop()
			s.Stack.Push(NewU256(0))
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.TLOAD, staticGas: 100, pops: 1, pushes: 1},
		tosca.R07_Istanbul, tosca.R12_Shanghai,
	)...)

	// --- TSTORE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.TSTORE,
		staticGas: 100,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			StorageAccessKeyParameter{},
			NumericParameter{},
		},
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
			Eq(ReadOnly(), false),
			BindTransientStorageToNonZero(Param(0)),
		},
		effect: Change(func(s *st.State) {
			key := s.Stack.Pop()
			value := s.Stack.Pop()
			s.TransientStorage.Set(key, value)
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		op:        vm.TSTORE,
		staticGas: 100,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			StorageAccessKeyParameter{},
			NumericParameter{},
		},
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
			Eq(ReadOnly(), false),
			BindTransientStorageToZero(Param(0)),
		},
		effect: Change(func(s *st.State) {
			key := s.Stack.Pop()
			value := s.Stack.Pop()
			s.TransientStorage.Set(key, value)
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.TSTORE, staticGas: 100, pops: 2},
		tosca.R07_Istanbul, tosca.R12_Shanghai,
	)...)

	rules = append(rules, Rule{
		Name: "tstore_read_only",
		Condition: And(
			AnyKnownRevision(),
			Eq(Status(), st.Running),
			Eq(Op(Pc()), vm.TSTORE),
			Eq(ReadOnly(), true),
		),
		Effect: FailEffect(),
	})

	// --- Stack PUSH0 ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.PUSH0,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R12_Shanghai, NewestSupportedRevision),
		},
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(0))
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.PUSH0, staticGas: 2, pushes: 1},
		tosca.R07_Istanbul, tosca.R11_Paris,
	)...)

	// --- MCOPY ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.MCOPY,
		staticGas: 3,
		pops:      3,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			MemoryOffsetParameter{},
			SizeParameter{},
		},
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
		},
		effect: Change(func(s *st.State) {
			destOffsetU256 := s.Stack.Pop()
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			srcCost, srcOffset, size := s.Memory.ExpansionCosts(offsetU256, sizeU256)
			destCost, destOffset, _ := s.Memory.ExpansionCosts(destOffsetU256, sizeU256)
			wordCountCost := tosca.Gas(3 * tosca.SizeInWords(size))
			expansionCost := max(srcCost, destCost)

			dynamicGas, overflow := sumWithOverflow(expansionCost, wordCountCost)
			if s.Gas < dynamicGas || overflow {
				s.Status = st.Failed
				return
			}
			s.Gas -= dynamicGas

			value := s.Memory.Read(srcOffset, size)
			s.Memory.Write(value, destOffset)
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.MCOPY, staticGas: 3, pops: 3},
		tosca.R07_Istanbul, tosca.R12_Shanghai,
	)...)

	// --- Stack PUSH ---

	for i := 1; i <= 32; i++ {
		rules = append(rules, pushOp(i)...)
	}

	// --- Stack POP ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.POP,
		staticGas: 2,
		pops:      1,
		pushes:    0,
		effect: Change(func(s *st.State) {
			s.Stack.Pop()
		}),
	})...)

	// --- Stack DUP ---

	for i := 1; i <= 16; i++ {
		rules = append(rules, dupOp(i)...)
	}

	// --- Stack SWAP ---

	for i := 1; i <= 16; i++ {
		rules = append(rules, swapOp(i)...)
	}

	// --- Stack DUPN ---

	rules = append(rules, dupNOp()...)
	rules = append(rules, invalidImmediateOp(vm.DUPN, 91, 127)...)
	rules = append(rules, unavailableOp(
		instruction{op: vm.DUPN, staticGas: 3, pops: 17, pushes: 18},
		tosca.R07_Istanbul, tosca.R15_Osaka,
	)...)

	// --- Stack SWAPN ---

	rules = append(rules, swapNOp()...)
	rules = append(rules, invalidImmediateOp(vm.SWAPN, 91, 127)...)
	rules = append(rules, unavailableOp(
		instruction{op: vm.SWAPN, staticGas: 3, pops: 18, pushes: 18},
		tosca.R07_Istanbul, tosca.R15_Osaka,
	)...)

	// --- Stack EXCHANGE ---

	rules = append(rules, exchangeOp()...)
	rules = append(rules, invalidImmediateOp(vm.EXCHANGE, 82, 127)...)
	rules = append(rules, unavailableOp(
		instruction{op: vm.EXCHANGE, staticGas: 3, pops: 3, pushes: 3},
		tosca.R07_Istanbul, tosca.R15_Osaka,
	)...)

	// --- LOG ---

	for i := 0; i <= 4; i++ {
		rules = append(rules, logOp(i)...)
	}

	// --- ADDRESS ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.ADDRESS,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256FromBytes(s.CallContext.AccountAddress[:]...))
		}),
	})...)

	// --- ORIGIN ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.ORIGIN,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256FromBytes(s.TransactionContext.OriginAddress[:]...))
		}),
	})...)

	// --- CALLER ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CALLER,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256FromBytes(s.CallContext.CallerAddress[:]...))
		}),
	})...)

	// --- CALLVALUE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CALLVALUE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.CallContext.Value)
		}),
	})...)

	// --- NUMBER ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.NUMBER,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(s.BlockContext.BlockNumber))
		}),
	})...)

	// --- BLOCKHASH ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.BLOCKHASH,
		staticGas: 20,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			InRange256FromCurrentBlock(Param(0)),
		},
		parameters: []Parameter{NumericParameter{}},
		effect: Change(func(s *st.State) {
			targetBlockNumber := s.Stack.Pop()
			index := s.BlockContext.BlockNumber - targetBlockNumber.Uint64()
			hash := s.RecentBlockHashes.Get(index - 1)
			s.Stack.Push(NewU256FromBytes(hash[:]...))
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		op:        vm.BLOCKHASH,
		name:      "_out_of_range",
		staticGas: 20,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			OutOfRange256FromCurrentBlock(Param(0)),
		},
		parameters: []Parameter{NumericParameter{}},
		effect: Change(func(s *st.State) {
			s.Stack.Pop()
			s.Stack.Push(NewU256(0))
		}),
	})...)

	// --- COINBASE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.COINBASE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256FromBytes(s.BlockContext.CoinBase[:]...))
		}),
	})...)

	// --- GASLIMIT ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.GASLIMIT,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(s.BlockContext.GasLimit))
		}),
	})...)

	// --- DIFFICULTY / PREVRANDAO ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.PREVRANDAO,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.BlockContext.PrevRandao)
		}),
	})...)

	// --- GASPRICE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.GASPRICE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.BlockContext.GasPrice)
		}),
	})...)

	// --- EXTCODESIZE ---

	for _, revisions := range repricedRevisionRanges(tosca.R09_Berlin) {
		costs := gasCostsOf(revisions.first)

		// cold
		rules = append(rules, rulesFor(instruction{
			op:        vm.EXTCODESIZE,
			staticGas: costs.codeRead + costs.coldAccountAccess, // dynamic cost for cold address
			pops:      1,
			pushes:    1,
			conditions: []Condition{
				RevisionBounds(revisions.first, revisions.last),
				IsAddressCold(Param(0)),
			},
			parameters: []Parameter{
				AddressParameter{},
			},
			effect: Change(func(s *st.State) {
				address := NewAddress(s.Stack.Pop())
				size := s.Accounts.GetCode(address).Length()
				s.Stack.Push(NewU256(uint64(size)))
				s.Accounts.MarkWarm(address)
			}),
			name: "_cold_" + revisions.name(),
		})...)

		// warm
		rules = append(rules, rulesFor(instruction{
			op:        vm.EXTCODESIZE,
			staticGas: costs.codeRead + warmAccess, // dynamic cost for warm address
			pops:      1,
			pushes:    1,
			conditions: []Condition{
				RevisionBounds(revisions.first, revisions.last),
				IsAddressWarm(Param(0)),
			},
			parameters: []Parameter{
				AddressParameter{},
			},
			effect: Change(func(s *st.State) {
				address := NewAddress(s.Stack.Pop())
				size := s.Accounts.GetCode(address).Length()
				s.Stack.Push(NewU256(uint64(size)))
			}),
			name: "_warm_" + revisions.name(),
		})...)
	}

	// pre Berlin
	rules = append(rules, rulesFor(instruction{
		op:        vm.EXTCODESIZE,
		staticGas: 700,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			IsRevision(tosca.R07_Istanbul),
		},
		parameters: []Parameter{
			AddressParameter{},
		},
		effect: Change(func(s *st.State) {
			address := NewAddress(s.Stack.Pop())
			size := s.Accounts.GetCode(address).Length()
			s.Stack.Push(NewU256(uint64(size)))
		}),
		name: "_preBerlin",
	})...)

	// --- EXTCODECOPY ---

	for _, revisions := range repricedRevisionRanges(tosca.R09_Berlin) {
		costs := gasCostsOf(revisions.first)

		// cold
		rules = append(rules, rulesFor(instruction{
			op:        vm.EXTCODECOPY,
			staticGas: costs.codeRead + costs.coldAccountAccess,
			pops:      4,
			pushes:    0,
			conditions: []Condition{
				RevisionBounds(revisions.first, revisions.last),
				IsAddressCold(Param(0)),
			},
			parameters: []Parameter{
				AddressParameter{},
				MemoryOffsetParameter{},
				DataOffsetParameter{},
				SizeParameter{}},
			effect: Change(func(s *st.State) {
				extCodeCopyEffect(s, true)
			}),
			name: "_cold_" + revisions.name(),
		})...)

		// warm
		rules = append(rules, rulesFor(instruction{
			op:        vm.EXTCODECOPY,
			staticGas: costs.codeRead + warmAccess,
			pops:      4,
			pushes:    0,
			conditions: []Condition{
				RevisionBounds(revisions.first, revisions.last),
				IsAddressWarm(Param(0)),
			},
			parameters: []Parameter{
				AddressParameter{},
				MemoryOffsetParameter{},
				DataOffsetParameter{},
				SizeParameter{}},
			effect: Change(func(s *st.State) {
				extCodeCopyEffect(s, false)
			}),
			name: "_warm_" + revisions.name(),
		})...)
	}

	// pre Berlin
	rules = append(rules, rulesFor(instruction{
		op:        vm.EXTCODECOPY,
		staticGas: 700,
		pops:      4,
		pushes:    0,
		conditions: []Condition{
			IsRevision(tosca.R07_Istanbul),
		},
		parameters: []Parameter{
			AddressParameter{},
			MemoryOffsetParameter{},
			DataOffsetParameter{},
			SizeParameter{}},
		effect: Change(func(s *st.State) {
			extCodeCopyEffect(s, false)
		}),
		name: "_preBerlin",
	})...)

	// --- TIMESTAMP ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.TIMESTAMP,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(s.BlockContext.TimeStamp))
		}),
	})...)

	// --- BASEFEE ---

	rules = append(rules, rulesFor(instruction{
		op:         vm.BASEFEE,
		staticGas:  2,
		pops:       0,
		pushes:     1,
		conditions: []Condition{RevisionBounds(tosca.R10_London, NewestSupportedRevision)},
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.BlockContext.BaseFee)
		}),
	})...)
	rules = append(rules, unavailableOp(
		instruction{op: vm.BASEFEE, staticGas: 2, pushes: 1},
		tosca.R07_Istanbul, tosca.R09_Berlin,
	)...)

	// --- BLOBHASH ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.BLOBHASH,
		staticGas: 3,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
			HasBlobHash(Param(0)),
		},
		parameters: []Parameter{NumericParameter{}},
		effect: Change(func(s *st.State) {
			indexU256 := s.Stack.Pop()
			s.Stack.Push(NewU256FromBytes(s.TransactionContext.BlobHashes[indexU256.Uint64()][:]...))
		}),
	})...)

	rules = append(rules, rulesFor(instruction{
		op:        vm.BLOBHASH,
		name:      "_out_of_range",
		staticGas: 3,
		pops:      1,
		pushes:    1,
		conditions: []Condition{
			RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision),
			HasNoBlobHash(Param(0)),
		},
		parameters: []Parameter{NumericParameter{}},
		effect: Change(func(s *st.State) {
			s.Stack.Pop()
			s.Stack.Push(NewU256(0))
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.BLOBHASH, staticGas: 3, pops: 1, pushes: 1},
		tosca.R07_Istanbul, tosca.R12_Shanghai,
	)...)

	// --- BLOBBASEFEE ---

	rules = append(rules, rulesFor(instruction{
		op:         vm.BLOBBASEFEE,
		staticGas:  2,
		pops:       0,
		pushes:     1,
		conditions: []Condition{RevisionBounds(tosca.R13_Cancun, NewestSupportedRevision)},
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.BlockContext.BlobBaseFee)
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.BLOBBASEFEE, staticGas: 2, pushes: 1},
		tosca.R07_Istanbul, tosca.R12_Shanghai,
	)...)

	// --- SLOTNUM ---

	rules = append(rules, rulesFor(instruction{
		op:         vm.SLOTNUM,
		staticGas:  2,
		pops:       0,
		pushes:     1,
		conditions: []Condition{RevisionBounds(tosca.R16_Amsterdam, NewestSupportedRevision)},
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(s.BlockContext.SlotNumber))
		}),
	})...)

	rules = append(rules, unavailableOp(
		instruction{op: vm.SLOTNUM, staticGas: 2, pushes: 1},
		tosca.R07_Istanbul, tosca.R15_Osaka,
	)...)

	// --- EXTCODEHASH ---

	for _, revision := range tosca.GetAllKnownRevisions() {
		for _, warm := range []bool{true, false} {
			for _, isEmpty := range []bool{true, false} {
				name := "_" + revision.String()
				staticGas := tosca.Gas(warmAccess)
				conditions := []Condition{IsRevision(revision)}

				if warm {
					name += "_warm"
					conditions = append(conditions, IsAddressWarm(Param(0)))
				} else {
					name += "_cold"
					staticGas = gasCostsOf(revision).coldAccountAccess
					conditions = append(conditions, IsAddressCold(Param(0)))
				}

				if revision < tosca.R09_Berlin {
					staticGas = 700
				}

				if isEmpty {
					name += "_empty"
					conditions = append(conditions, AccountIsEmpty(Param(0)))
				} else {
					name += "_not_empty"
					conditions = append(conditions, AccountIsNotEmpty(Param(0)))
				}

				rules = append(rules, rulesFor(instruction{
					op:         vm.EXTCODEHASH,
					name:       name,
					staticGas:  staticGas,
					pops:       1,
					pushes:     1,
					conditions: conditions,
					parameters: []Parameter{
						AddressParameter{},
					},
					effect: Change(func(s *st.State) {
						address := NewAddress(s.Stack.Pop())
						if s.Accounts.IsEmpty(address) {
							s.Stack.Push(NewU256(0))
						} else {
							hash := s.Accounts.GetCodeHash(address)
							s.Stack.Push(NewU256FromBytes(hash[:]...))
						}
						if revision >= tosca.R09_Berlin && !warm {
							s.Accounts.MarkWarm(address)
						}
					}),
				})...)
			}
		}
	}

	// --- CHAINID ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CHAINID,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.BlockContext.ChainID)
		}),
	})...)

	// --- CODESIZE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CODESIZE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(uint64(s.Code.Length())))
		}),
	})...)

	// --- CODECOPY ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CODECOPY,
		staticGas: 3,
		pops:      3,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			DataOffsetParameter{},
			SizeParameter{}},
		effect: Change(func(s *st.State) {
			destOffsetU256 := s.Stack.Pop()
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			cost, destOffset, size := s.Memory.ExpansionCosts(destOffsetU256, sizeU256)
			cost, overflow := sumWithOverflow(cost, tosca.Gas(3*tosca.SizeInWords(size)))
			if s.Gas < cost || overflow {
				s.Status = st.Failed
				return
			}
			s.Gas -= cost

			start := offsetU256.Uint64()
			if offsetU256.Gt(NewU256(uint64(s.Code.Length()))) {
				start = uint64(s.Code.Length())
			}
			end := min(start+size, uint64(s.Code.Length()))

			codeCopy := make([]byte, size)
			_ = s.Code.CopyCodeSlice(int(start), int(end), codeCopy)

			s.Memory.Write(codeCopy, destOffset)
		}),
	})...)

	// --- CALLDATASIZE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CALLDATASIZE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(uint64(s.CallData.Length())))
		}),
	})...)

	// --- CALLDATALOAD ---

	rules = append(rules, rulesFor(instruction{
		op:         vm.CALLDATALOAD,
		staticGas:  3,
		pops:       1,
		pushes:     1,
		parameters: []Parameter{MemoryOffsetParameter{}},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			pushData := NewU256(0)

			len := s.CallData.Length()
			if offsetU256.IsUint64() {
				start := min(offsetU256.Uint64(), uint64(len))
				end := min(start+32, uint64(len))
				data := RightPadSlice(s.CallData.Get(start, end), 32)
				pushData = NewU256FromBytes(data...)
			}

			s.Stack.Push(pushData)
		}),
	})...)

	// --- CALLDATACOPY ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.CALLDATACOPY,
		staticGas: 3,
		pops:      3,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			DataOffsetParameter{},
			SizeParameter{}},
		effect: Change(func(s *st.State) {
			destOffsetU256 := s.Stack.Pop()
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			expansionCost, destOffset, size := s.Memory.ExpansionCosts(destOffsetU256, sizeU256)
			expansionCost, overflow := sumWithOverflow(expansionCost, tosca.Gas(3*tosca.SizeInWords(size)))
			if s.Gas < expansionCost || overflow {
				s.Status = st.Failed
				return
			}
			s.Gas -= expansionCost

			start := offsetU256.Uint64()
			len := s.CallData.Length()
			if offsetU256.Gt(NewU256(uint64(len))) {
				start = uint64(len)
			}
			end := min(start+size, uint64(len))
			dataBuffer := RightPadSlice(s.CallData.Get(start, end), int(size))
			s.Memory.Write(dataBuffer, destOffset)
		}),
	})...)

	// --- SELFBALANCE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.SELFBALANCE,
		staticGas: 5,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			address := s.CallContext.AccountAddress
			balance := s.Accounts.GetBalance(address)
			s.Stack.Push(balance)
		}),
	})...)

	// --- RETURNDATASIZE ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.RETURNDATASIZE,
		staticGas: 2,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(NewU256(uint64(s.LastCallReturnData.Length())))
		}),
	})...)

	// --- RETURNDATACOPY ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.RETURNDATACOPY,
		staticGas: 3,
		pops:      3,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			DataOffsetParameter{},
			SizeParameter{}},
		effect: Change(func(s *st.State) {
			memOffsetU256 := s.Stack.Pop()
			dataOffsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			// dataOffset + size overflows OR dataOffset + size is larger than RETURNDATASIZE.
			dataOffset := dataOffsetU256.Uint64()
			readUntil, overflow := sumWithOverflow(dataOffset, sizeU256.Uint64())
			if !dataOffsetU256.IsUint64() || !sizeU256.IsUint64() || overflow ||
				readUntil > uint64(s.LastCallReturnData.Length()) {
				s.Status = st.Failed
				return
			}

			expansionCost, memOffset, size := s.Memory.ExpansionCosts(memOffsetU256, sizeU256)
			expansionCost, overflow = sumWithOverflow(expansionCost, tosca.Gas(3*tosca.SizeInWords(size)))
			if s.Gas < expansionCost || overflow {
				s.Status = st.Failed
				return
			}
			s.Gas -= expansionCost

			s.Memory.Write(s.LastCallReturnData.Get(dataOffset, readUntil), memOffset)
		}),
	})...)

	// --- RETURN ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.RETURN,
		staticGas: 0,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			SizeParameter{}},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			expansionCost, offset, size := s.Memory.ExpansionCosts(offsetU256, sizeU256)
			if s.Gas < expansionCost {
				s.Status = st.Failed
				return
			}
			s.Gas -= expansionCost

			s.ReturnData = NewBytes(s.Memory.Read(offset, size))
			s.Status = st.Stopped
		}),
	})...)

	// --- REVERT ---

	rules = append(rules, rulesFor(instruction{
		op:        vm.REVERT,
		staticGas: 0,
		pops:      2,
		pushes:    0,
		parameters: []Parameter{
			MemoryOffsetParameter{},
			SizeParameter{}},
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			expansionCost, offset, size := s.Memory.ExpansionCosts(offsetU256, sizeU256)
			if s.Gas < expansionCost {
				s.Status = st.Failed
				return
			}
			s.Gas -= expansionCost

			s.ReturnData = NewBytes(s.Memory.Read(offset, size))
			s.Status = st.Reverted
		}),
	})...)

	// --- CALL, CALLCODE, STATICCALL and DELEGATECALL ---

	rules = append(rules, getRulesForAllCallTypes()...)

	// --- SELFDESTRUCT ---

	for revision := tosca.R07_Istanbul; revision <= NewestSupportedRevision; revision++ {
		for _, originatorHasFunds := range []bool{true, false} {
			for _, beneficiary := range []selfDestructBeneficiary{
				beneficiaryIsOriginator,
				beneficiaryIsEmptyAccount,
				beneficiaryIsNonEmptyAccount,
			} {
				for _, beneficiaryAccountIsWarm := range []bool{true, false} {
					for _, hasSelfDestructed := range []bool{true, false} {
						for _, isNewContract := range []bool{true, false} {
							rules = append(rules, makeSelfDestructRules(
								revision,
								originatorHasFunds,
								hasSelfDestructed,
								beneficiary,
								beneficiaryAccountIsWarm,
								isNewContract,
							)...)
						}
					}
				}
			}
		}
	}

	rules = append(rules, rulesFor(instruction{
		op:        vm.SELFDESTRUCT,
		name:      "_staticcall",
		staticGas: 5000,
		pops:      1,
		conditions: []Condition{
			Eq(ReadOnly(), true),
			AnyKnownRevision(),
		},
		effect: FailEffect(),
	})...)

	// --- CREATE and CREATE2 ---

	// Whether the new account is empty, and thus charged, is left to the effect.
	for _, revisions := range repricedRevisionRanges(MinRevision) {
		revisionBounds := RevisionBounds(revisions.first, revisions.last)
		costs := gasCostsOf(revisions.first)
		reservoirs := reservoirCases(costs.accountCreationState, 0)

		rules = append(rules, rulesFor(instruction{
			op:        vm.CREATE,
			name:      "_static_" + revisions.name(),
			staticGas: costs.createAccess,
			pops:      3,
			pushes:    1,
			conditions: []Condition{
				revisionBounds,
				Eq(ReadOnly(), true),
			},
			parameters: []Parameter{
				ValueParameter{},
				MemoryOffsetParameter{},
				InitCodeSizeParameter{},
			},
			effect: FailEffect(),
		})...)

		for _, reservoir := range reservoirs {
			rules = append(rules, rulesFor(instruction{
				op:        vm.CREATE,
				name:      "_" + revisions.name() + reservoir.nameSuffix,
				staticGas: costs.createAccess,
				pops:      3,
				pushes:    1,
				conditions: append([]Condition{
					revisionBounds,
					Eq(ReadOnly(), false),
				}, reservoir.conditions...),
				parameters: []Parameter{
					ValueParameter{},
					MemoryOffsetParameter{},
					InitCodeSizeParameter{},
				},
				effect: Change(func(s *st.State) {
					createEffect(s, tosca.Create)
				}),
			})...)
		}

		rules = append(rules, rulesFor(instruction{
			op:        vm.CREATE2,
			name:      "_static_" + revisions.name(),
			staticGas: costs.createAccess,
			pops:      4,
			pushes:    1,
			conditions: []Condition{
				revisionBounds,
				Eq(ReadOnly(), true),
			},
			parameters: []Parameter{
				ValueParameter{},
				MemoryOffsetParameter{},
				InitCodeSizeParameter{},
				NumericParameter{},
			},
			effect: FailEffect(),
		})...)

		for _, reservoir := range reservoirs {
			rules = append(rules, rulesFor(instruction{
				op:        vm.CREATE2,
				name:      "_" + revisions.name() + reservoir.nameSuffix,
				staticGas: costs.createAccess,
				pops:      4,
				pushes:    1,
				conditions: append([]Condition{
					revisionBounds,
					Eq(ReadOnly(), false),
				}, reservoir.conditions...),
				parameters: []Parameter{
					ValueParameter{},
					MemoryOffsetParameter{},
					InitCodeSizeParameter{},
					NumericParameter{},
				},
				effect: Change(func(s *st.State) {
					createEffect(s, tosca.Create2)
				}),
			})...)
		}
	}

	// --- End ---

	return rules
}

func createEffect(s *st.State, callKind tosca.CallKind) {
	valueU256 := s.Stack.Pop()
	offsetU256 := s.Stack.Pop()
	sizeU256 := s.Stack.Pop()
	var saltU256 U256

	memExpCost, offset, size := s.Memory.ExpansionCosts(offsetU256, sizeU256)
	dynamicGas := memExpCost
	overflow := false

	if s.Revision >= tosca.R12_Shanghai {
		const InitCodeWordGas = 2 // Once per word of the init code when creating a contract.

		maxInitCodeSize := uint64(2 * 24576)
		if s.Revision >= tosca.R16_Amsterdam {
			maxInitCodeSize = 2 * 65536
		}

		if !sizeU256.IsUint64() || size > maxInitCodeSize {
			s.Status = st.Failed
			return
		}
		dynamicGas, overflow = sumWithOverflow(dynamicGas, tosca.Gas(InitCodeWordGas*tosca.SizeInWords(size)))
		if overflow {
			s.Status = st.Failed
			return
		}

	}

	if callKind == tosca.Create2 {
		saltU256 = s.Stack.Pop()
		dynamicGas, overflow = sumWithOverflow(dynamicGas, tosca.Gas(6*tosca.SizeInWords(size)))
		if overflow {
			s.Status = st.Failed
			return
		}
	}

	if s.Gas < dynamicGas {
		s.Status = st.Failed
		return
	}
	s.Gas -= dynamicGas
	input := s.Memory.Read(offset, size)

	if !valueU256.IsZero() {
		balance := s.Accounts.GetBalance(s.CallContext.AccountAddress)
		if balance.Lt(valueU256) {
			s.Stack.Push(AddressToU256(tosca.Address{}))
			s.LastCallReturnData = Bytes{}
			return
		}
	}

	// Charged before the gas handed to the initialization is determined. The
	// call depth and nonce checks that may abort a creation are not modeled.
	accountCreationStateGas := tosca.Gas(0)
	if s.Accounts.IsEmpty(newContractAddress(callKind, s.CallContext.AccountAddress, saltU256, input)) {
		accountCreationStateGas = gasCostsOf(s.Revision).accountCreationState
	}
	if !chargeStateGas(s, accountCreationStateGas) {
		s.Status = st.Failed
		return
	}

	limit := s.Gas - s.Gas/64

	res := s.CallJournal.Call(callKind, tosca.CallParameters{
		Sender:   s.CallContext.AccountAddress,
		Value:    valueU256.Bytes32be(),
		Gas:      limit,
		StateGas: max(0, s.StateGas),
		Input:    input,
		Salt:     saltU256.Bytes32be(),
	})

	s.Gas -= limit - res.GasLeft
	absorbStateGas(s, res.StateGasCharged)
	s.GasRefund += res.GasRefund

	if !res.Success {
		refundStateGas(s, accountCreationStateGas)
		s.Stack.Push(AddressToU256(tosca.Address{}))
		s.LastCallReturnData = NewBytes(res.Output)
		return
	}
	s.LastCallReturnData = Bytes{}
	s.Stack.Push(AddressToU256(res.CreatedAddress))
}

// newContractAddress assumes a nonce of 0, as the CT does not model nonces.
func newContractAddress(kind tosca.CallKind, sender tosca.Address, salt U256, initCode []byte) tosca.Address {
	var preimage []byte
	if kind == tosca.Create2 {
		saltBytes := salt.Bytes32be()
		preimage = slices.Concat([]byte{0xff}, sender[:], saltBytes[:], keccak256(initCode))
	} else {
		// The RLP encoding of the list [sender, 0].
		preimage = slices.Concat([]byte{0xd6, 0x94}, sender[:], []byte{0x80})
	}
	return tosca.Address(keccak256(preimage)[12:])
}

func keccak256(data []byte) []byte {
	hasher := sha3.NewLegacyKeccak256()
	hasher.Write(data)
	return hasher.Sum(nil)
}

func binaryOpWithDynamicCost(
	op vm.OpCode,
	costs tosca.Gas,
	effect func(a, b U256) U256,
	dynamicCost func(a, b U256) tosca.Gas,
) []Rule {
	return rulesFor(instruction{
		op:        op,
		staticGas: costs,
		pops:      2,
		pushes:    1,
		parameters: []Parameter{
			NumericParameter{},
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			a := s.Stack.Pop()
			b := s.Stack.Pop()
			dynamicCost := dynamicCost(a, b)
			// TODO: Improve handling of dynamic gas through dedicated constraint.
			if s.Gas < dynamicCost {
				s.Status = st.Failed
				return
			}
			s.Gas -= dynamicCost
			s.Stack.Push(effect(a, b))
		}),
	})
}

func binaryOp(
	op vm.OpCode,
	costs tosca.Gas,
	effect func(a, b U256) U256,
) []Rule {
	return binaryOpWithDynamicCost(op, costs, effect, func(_, _ U256) tosca.Gas { return 0 })
}

func trinaryOp(
	op vm.OpCode,
	costs tosca.Gas,
	effect func(a, b, c U256) U256,
) []Rule {
	return rulesFor(instruction{
		op:        op,
		staticGas: costs,
		pops:      3,
		pushes:    1,
		parameters: []Parameter{
			NumericParameter{},
			NumericParameter{},
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			a := s.Stack.Pop()
			b := s.Stack.Pop()
			c := s.Stack.Pop()
			s.Stack.Push(effect(a, b, c))
		}),
	})
}

func unaryOp(
	op vm.OpCode,
	costs tosca.Gas,
	effect func(a U256) U256,
) []Rule {
	return rulesFor(instruction{
		op:        op,
		staticGas: costs,
		pops:      1,
		pushes:    1,
		parameters: []Parameter{
			NumericParameter{},
		},
		effect: Change(func(s *st.State) {
			a := s.Stack.Pop()
			s.Stack.Push(effect(a))
		}),
	})
}

func pushOp(n int) []Rule {
	op := vm.OpCode(int(vm.PUSH1) + n - 1)
	return rulesFor(instruction{
		op:        op,
		staticGas: 3,
		pops:      0,
		pushes:    1,
		effect: Change(func(s *st.State) {
			data := make([]byte, n)
			for i := range n {
				b, err := s.Code.GetData(int(s.Pc) + i)
				// This panic will never be triggered because the code generator always ensures that
				// after a PUSHX op there are X data bytes. This should be fixed by #592
				if err != nil {
					panic(err)
				}
				data[i] = b
			}
			s.Stack.Push(NewU256FromBytes(data...))
			s.Pc += uint16(n)
		}),
	})
}

// An implementation does not necessarily do `n` pops and `n+1` pushes, since arbitrary stack positions could be accessed directly.
// However, the result is as if `n` pops and `n+1` pushes were performed.
func dupOp(n int) []Rule {
	op := vm.OpCode(int(vm.DUP1) + n - 1)
	return rulesFor(instruction{
		op:        op,
		staticGas: 3,
		pops:      n,
		pushes:    n + 1,
		effect: Change(func(s *st.State) {
			s.Stack.Push(s.Stack.Get(n - 1))
		}),
	})
}

// An implementation does not necessarily do `n` pops and `n+1` pushes, since arbitrary stack positions could be accessed directly.
// However, the result is as if `n` pops and `n+1` pushes were performed.
func swapOp(n int) []Rule {
	op := vm.OpCode(int(vm.SWAP1) + n - 1)
	return rulesFor(instruction{
		op:        op,
		staticGas: 3,
		pops:      n + 1,
		pushes:    n + 1,
		effect: Change(func(s *st.State) {
			a := s.Stack.Get(0)
			b := s.Stack.Get(n)
			s.Stack.Set(0, b)
			s.Stack.Set(n, a)
		}),
	})
}

// DUPN, SWAPN and EXCHANGE read their immediate operand like PUSH reads its
// data, in the effect, so one rule set covers all valid operands. pops is the
// fewest stack elements any valid operand needs and maxStackReach the deepest
// element one reaches, the effect fails if the operand at hand reaches below the
// stack.
func dupNOp() []Rule {
	return rulesFor(instruction{
		op:            vm.DUPN,
		staticGas:     3,
		pops:          17,
		maxStackReach: 235,
		pushes:        18,
		conditions: []Condition{
			RevisionBounds(tosca.R16_Amsterdam, NewestSupportedRevision),
			Or(Le(Immediate(), 90), Ge(Immediate(), 128)),
		},
		effect: Change(func(s *st.State) {
			n := decodeSingleImmediate(s.Code.GetByte(int(s.Pc)))
			if s.Stack.Size() < n {
				s.Status = st.Failed
				return
			}
			s.Stack.Push(s.Stack.Get(n - 1))
			s.Pc++
		}),
	})
}

func swapNOp() []Rule {
	return rulesFor(instruction{
		op:            vm.SWAPN,
		staticGas:     3,
		pops:          18,
		maxStackReach: 236,
		pushes:        18,
		conditions: []Condition{
			RevisionBounds(tosca.R16_Amsterdam, NewestSupportedRevision),
			Or(Le(Immediate(), 90), Ge(Immediate(), 128)),
		},
		effect: Change(func(s *st.State) {
			n := decodeSingleImmediate(s.Code.GetByte(int(s.Pc)))
			if s.Stack.Size() < n+1 {
				s.Status = st.Failed
				return
			}
			a := s.Stack.Get(0)
			b := s.Stack.Get(n)
			s.Stack.Set(0, b)
			s.Stack.Set(n, a)
			s.Pc++
		}),
	})
}

func exchangeOp() []Rule {
	return rulesFor(instruction{
		op:            vm.EXCHANGE,
		staticGas:     3,
		pops:          3,
		maxStackReach: 30,
		pushes:        3,
		conditions: []Condition{
			RevisionBounds(tosca.R16_Amsterdam, NewestSupportedRevision),
			Or(Le(Immediate(), 81), Ge(Immediate(), 128)),
		},
		effect: Change(func(s *st.State) {
			n, m := decodePairImmediate(s.Code.GetByte(int(s.Pc)))
			if s.Stack.Size() < m+1 {
				s.Status = st.Failed
				return
			}
			a := s.Stack.Get(n)
			b := s.Stack.Get(m)
			s.Stack.Set(n, b)
			s.Stack.Set(m, a)
			s.Pc++
		}),
	})
}

// decodeSingleImmediate decodes an operand of DUPN or SWAPN outside [91, 127]
// into the stack depth it addresses, a value in [17, 235].
func decodeSingleImmediate(x byte) int {
	return (int(x) + 145) % 256
}

// decodePairImmediate decodes an operand of EXCHANGE outside [82, 127] into the
// pair of stack positions it addresses, with 1 <= n < m and n+m <= 30.
func decodePairImmediate(x byte) (n int, m int) {
	// The XOR moves the excluded byte range out of the 210 encodable positions
	// of a 16x16 grid, of which the upper triangle holds the pairs with m <= 16
	// and the lower triangle the pairs with m > 16.
	q, r := int(x^143)/16, int(x^143)%16
	if q < r {
		return q + 1, r + 1
	}
	return r + 1, 29 - q
}

// boundaryCase is one side of a boundary at which an instruction fails if it is
// available. Whether a failing instruction fails does not depend on such a
// boundary, but a rule not constraining it yields no test case beyond it,
// leaving the combination of both failures uncovered.
type boundaryCase struct {
	nameSuffix string
	condition  Condition
}

// gasBoundaryCases splits a rule for a failing instruction along the gas
// boundary of that instruction.
func gasBoundaryCases(staticGas tosca.Gas) []boundaryCase {
	return []boundaryCase{
		{"", Ge(Gas(), staticGas)},
		{"_and_too_little_gas", Lt(Gas(), staticGas)},
	}
}

// invalidImmediateOp fails the instruction for operands in [first, last],
// regardless of the stack.
func invalidImmediateOp(op vm.OpCode, first, last byte) []Rule {
	res := []Rule{}
	for _, gas := range gasBoundaryCases(3) {
		res = append(res, Rule{
			Name: fmt.Sprintf("%v_with_invalid_immediate%v",
				strings.ToLower(op.String()), gas.nameSuffix),
			Condition: And(
				RevisionBounds(tosca.R16_Amsterdam, NewestSupportedRevision),
				Eq(Status(), st.Running),
				Eq(Op(Pc()), op),
				IsCode(Pc()),
				Ge(Immediate(), first),
				Le(Immediate(), last),
				gas.condition,
			),
			Effect: FailEffect(),
		})
	}
	return res
}

// unavailableOp produces the rules for an instruction that is not part of the
// instruction set of the given revisions, and thus fails independently of the
// rest of the state. The price and stack usage of the instruction in the
// revisions it is available in are only needed to cover the combinations of the
// unknown instruction with running out of gas and with a full stack.
func unavailableOp(i instruction, first, last tosca.Revision) []Rule {
	cases := gasBoundaryCases(i.staticGas)
	if i.pushes > i.pops {
		cases = append(cases, boundaryCase{
			"_and_not_enough_space", Ge(StackSize(), st.MaxStackSize),
		})
	}
	res := []Rule{}
	for _, c := range cases {
		res = append(res, Rule{
			Name: fmt.Sprintf("%v_invalid_revision%v",
				strings.ToLower(i.op.String()), c.nameSuffix),
			Condition: And(
				RevisionBounds(first, last),
				Eq(Status(), st.Running),
				Eq(Op(Pc()), i.op),
				IsCode(Pc()),
				c.condition,
			),
			Effect: FailEffect(),
		})
	}
	return res
}

func extCodeCopyEffect(s *st.State, markWarm bool) {
	address := NewAddress(s.Stack.Pop())
	destOffsetU256 := s.Stack.Pop()
	offsetU256 := s.Stack.Pop()
	sizeU256 := s.Stack.Pop()

	cost, destOffset, size := s.Memory.ExpansionCosts(destOffsetU256, sizeU256)
	cost, overflow := sumWithOverflow(cost, tosca.Gas(3*tosca.SizeInWords(size)))
	if s.Gas < cost || overflow {
		s.Status = st.Failed
		return
	}
	s.Gas -= cost

	start := offsetU256.Uint64()
	codeSize := uint64(s.Accounts.GetCode(address).Length())
	if offsetU256.Gt(NewU256(codeSize)) {
		start = codeSize
	}
	end := min(start+size, codeSize)

	codeCopy := RightPadSlice(s.Accounts.GetCode(address).ToBytes()[start:end], int(size))

	s.Memory.Write(codeCopy, destOffset)
	if markWarm {
		s.Accounts.MarkWarm(address)
	}
}

type sstoreOpParams struct {
	revision    tosca.Revision
	warm        bool
	config      tosca.StorageStatus
	gasCost     tosca.Gas
	gasRefund   tosca.Gas
	stateCost   tosca.Gas
	stateRefund tosca.Gas
}

func sstoreOpRegular(params sstoreOpParams) []Rule {
	name := fmt.Sprintf("_%v_%v", params.revision, params.config)

	conditions := []Condition{}
	if params.revision >= tosca.R09_Berlin {
		if params.warm {
			name += "_warm"
			conditions = append(conditions, IsStorageWarm(Param(0)))
		} else {
			name += "_cold"
			conditions = append(conditions, IsStorageCold(Param(0)))
		}
	}

	// EIP-2200 introduced a minimum amount of available gas for SSTORE.
	// The gas price still does not change for configurations smaller than the minimum.
	gasLimit := tosca.Gas(2301) // EIP2200
	priceDiff := tosca.Gas(0)
	if params.gasCost > gasLimit {
		gasLimit = params.gasCost
	} else {
		priceDiff = gasLimit - params.gasCost
	}

	conditions = append(conditions,
		IsRevision(params.revision),
		Eq(ReadOnly(), false),
		StorageConfiguration(params.config, Param(0), Param(1)),
	)

	rules := []Rule{}
	for _, reservoir := range reservoirCases(params.stateCost, params.stateRefund) {
		rules = append(rules, rulesFor(instruction{
			name:       name + reservoir.nameSuffix,
			op:         vm.SSTORE,
			staticGas:  gasLimit,
			pops:       2,
			pushes:     0,
			conditions: slices.Concat(conditions, reservoir.conditions),
			parameters: []Parameter{
				NumericParameter{},
				NumericParameter{},
			},
			effect: Change(func(s *st.State) {
				// We use the minimum available gas to generate the test cases.
				// The price difference is added back for configurations with lower gas cost.
				s.Gas += priceDiff

				if !chargeStateGas(s, params.stateCost) {
					s.Status = st.Failed
					return
				}
				refundStateGas(s, params.stateRefund)

				s.GasRefund += params.gasRefund
				key := s.Stack.Pop()
				value := s.Stack.Pop()
				s.Storage.SetCurrent(key, value)
				if s.Revision >= tosca.R09_Berlin {
					s.Storage.MarkWarm(key)
				}
			}),
		})...)
	}

	return rules
}

func sstoreOpReadOnlyMode(params sstoreOpParams) []Rule {
	name := fmt.Sprintf("_read_only_%v_%v", params.revision, params.config)

	gasLimit := max(
		// EIP2200
		params.gasCost, tosca.Gas(2301))

	rules := rulesFor(instruction{
		name:      name,
		op:        vm.SSTORE,
		staticGas: gasLimit,
		pops:      2,
		pushes:    0,
		conditions: []Condition{
			IsRevision(params.revision),
			Eq(ReadOnly(), true),
			StorageConfiguration(params.config, Param(0), Param(1)),
		},
		parameters: []Parameter{
			NumericParameter{},
			NumericParameter{},
		},
		effect: FailEffect(),
	})

	return rules
}

func logOp(n int) []Rule {
	op := vm.OpCode(int(vm.LOG0) + n)
	minGas := tosca.Gas(375 + 375*n)
	conditions := []Condition{
		Eq(ReadOnly(), false),
	}

	parameter := []Parameter{
		MemoryOffsetParameter{},
		SizeParameter{},
	}
	for range n {
		parameter = append(parameter, TopicParameter{})
	}

	rules := rulesFor(instruction{
		op:         op,
		staticGas:  minGas,
		pops:       2 + n,
		pushes:     0,
		conditions: conditions,
		parameters: parameter,
		effect: Change(func(s *st.State) {
			offsetU256 := s.Stack.Pop()
			sizeU256 := s.Stack.Pop()

			topics := []U256{}
			for range n {
				topics = append(topics, s.Stack.Pop())
			}

			memExpCost, offset, size := s.Memory.ExpansionCosts(offsetU256, sizeU256)
			if s.Gas < memExpCost {
				s.Status = st.Failed
				return
			}
			s.Gas -= memExpCost

			if s.Gas < tosca.Gas(8*size) {
				s.Status = st.Failed
				return
			}
			s.Gas -= tosca.Gas(8 * size)

			s.Logs.AddLog(s.Memory.Read(offset, size), topics...)
		}),
	})

	// Read only mode
	rules = append(rules, rulesFor(instruction{
		name:       "_read_only_mode",
		op:         op,
		staticGas:  minGas,
		pops:       2 + n,
		pushes:     0,
		parameters: parameter,
		conditions: []Condition{
			Eq(ReadOnly(), true),
		},
		effect: FailEffect(),
	})...)

	return rules
}

type selfDestructBeneficiary int

const (
	beneficiaryIsOriginator selfDestructBeneficiary = iota
	beneficiaryIsEmptyAccount
	beneficiaryIsNonEmptyAccount
)

func makeSelfDestructRules(
	revision tosca.Revision,
	originatorHasFunds bool,
	originatorHasSelfDestructedBefore bool,
	beneficiary selfDestructBeneficiary,
	beneficiaryAccountIsWarm bool,
	isNewContract bool,
) []Rule {

	name := "_" + revision.String()

	var originatorHasFundsCondition Condition
	if originatorHasFunds {
		originatorHasFundsCondition = Gt(Balance(SelfAddress()), NewU256(0))
		name += "_originator_has_funds"
	} else {
		originatorHasFundsCondition = Eq(Balance(SelfAddress()), NewU256(0))
		name += "_originator_has_no_funds"
	}

	// The originator is not split by emptiness: with funds it is never empty,
	// without funds its emptiness has no effect.
	var beneficiaryCondition Condition
	switch beneficiary {
	case beneficiaryIsOriginator:
		beneficiaryCondition = IsSelfAddress(Param(0))
		name += "_beneficiary_is_originator"
	case beneficiaryIsEmptyAccount:
		beneficiaryCondition = And(IsNotSelfAddress(Param(0)), AccountIsEmpty(Param(0)))
		name += "_beneficiary_is_empty"
	case beneficiaryIsNonEmptyAccount:
		beneficiaryCondition = And(IsNotSelfAddress(Param(0)), AccountIsNotEmpty(Param(0)))
		name += "_beneficiary_is_not_empty"
	}

	var beneficiaryWarm Condition
	if beneficiaryAccountIsWarm {
		beneficiaryWarm = IsAddressWarm(Param(0))
		name += "_beneficiary_warm"
	} else {
		beneficiaryWarm = IsAddressCold(Param(0))
		name += "_beneficiary_cold"
	}

	var hasSelfDestructedCondition Condition
	if originatorHasSelfDestructedBefore {
		hasSelfDestructedCondition = HasSelfDestructed()
		name += "_originator_has_self_destructed"
	} else {
		hasSelfDestructedCondition = HasNotSelfDestructed()
		name += "_originator_has_not_self_destructed"
	}

	var isNewContractCondition Condition
	if isNewContract {
		isNewContractCondition = IsNewContract()
		name += "_is_new_contract"
	} else {
		isNewContractCondition = IsNotNewContract()
		name += "_is_not_new_contract"
	}

	conditions := []Condition{
		Eq(ReadOnly(), false),
		IsRevision(revision),
		originatorHasFundsCondition,
		hasSelfDestructedCondition,
		beneficiaryCondition,
		beneficiaryWarm,
		isNewContractCondition,
	}

	stateCost := tosca.Gas(0)
	if originatorHasFunds && beneficiary == beneficiaryIsEmptyAccount {
		stateCost = gasCostsOf(revision).accountCreationState
	}

	rules := []Rule{}
	for _, reservoir := range reservoirCases(stateCost, 0) {
		rules = append(rules, rulesFor(instruction{
			op:         vm.SELFDESTRUCT,
			name:       name + reservoir.nameSuffix,
			staticGas:  5000,
			pops:       1,
			conditions: slices.Concat(conditions, reservoir.conditions),
			parameters: []Parameter{AddressParameter{}},
			effect:     Change(selfDestructEffect),
		})...)
	}
	return rules
}

// ethTransferLogEvent is the topic of the log EIP-7708 has value transfers emit,
// which reuses the signature of ERC-20's Transfer event. geth defines it as
// params.EthTransferLogEvent and builds the log in types.EthTransferLog.
var ethTransferLogEvent = NewU256FromBytes(keccak256([]byte("Transfer(address,address,uint256)"))...)

func selfDestructEffect(s *st.State) {
	// Behavior pre cancun: the current account is registered to be destroyed, and will be at the end of the current
	// transaction. The transfer of the current balance to the given account cannot fail. In particular,
	// the destination account code (if any) is not executed, or, if the account does not exist, the
	// balance is still added to the given address.

	beneficiaryAccount := s.Stack.Pop().Bytes20be()
	originatorAccount := s.CallContext.AccountAddress
	originatorBalance := s.Accounts.GetBalance(originatorAccount)

	dynamicCost := tosca.Gas(0)

	// Add warm-up costs if the beneficiary account is cold.
	if s.Revision > tosca.R07_Istanbul && !s.Accounts.IsWarm(beneficiaryAccount) {
		dynamicCost += gasCostsOf(s.Revision).coldAccountAccess
		s.Accounts.MarkWarm(beneficiaryAccount)
	}

	// Add costs for transferring the remaining balance.
	stateCost := tosca.Gas(0)
	if !originatorBalance.IsZero() {
		// If the target account is empty, the account creation fee is added.
		if s.Accounts.IsEmpty(beneficiaryAccount) {
			dynamicCost += gasCostsOf(s.Revision).selfDestructAccountCreation
			stateCost = gasCostsOf(s.Revision).accountCreationState
		}
	}

	// Charge the dynamic gas cost.
	if s.Gas < dynamicCost {
		s.Status = st.Failed
		return
	}
	s.Gas -= dynamicCost
	if !chargeStateGas(s, stateCost) {
		s.Status = st.Failed
		return
	}

	// Compute the refund.
	refund := tosca.Gas(0)
	if s.Revision < tosca.R10_London {
		if !s.HasSelfDestructed {
			refund = 24000
		}
	}
	s.GasRefund += refund

	// Keep a record of the self-destruct operation.

	if s.Revision < tosca.R13_Cancun || s.IsNewContract {
		s.HasSelfDestructed = true
		s.SelfDestructedJournal = append(
			s.SelfDestructedJournal,
			st.NewSelfDestructEntry(
				originatorAccount,
				beneficiaryAccount,
			),
		)
	}

	// A self-destruct to self moves no balance, so it logs no transfer.
	if s.Revision >= tosca.R16_Amsterdam && !originatorBalance.IsZero() && beneficiaryAccount != originatorAccount {
		amount := originatorBalance.Bytes32be()
		s.Logs.AddLog(
			amount[:],
			ethTransferLogEvent,
			NewU256FromBytes(originatorAccount[:]...),
			NewU256FromBytes(beneficiaryAccount[:]...),
		)
	}

	// After the self-destruct, this contract ends.
	s.Status = st.Stopped
}

func tooLittleGas(i instruction) []Rule {
	localConditions := append(i.conditions,
		AnyKnownRevision(),
		Eq(Status(), st.Running),
		Eq(Op(Pc()), i.op),
		IsCode(Pc()),
		Lt(Gas(), i.staticGas))
	return []Rule{{
		Name:      fmt.Sprintf("%v_with_too_little_gas%v", strings.ToLower(i.op.String()), i.name),
		Condition: And(localConditions...),
		Effect:    FailEffect(),
	}}
}

func notEnoughSpace(i instruction) []Rule {
	localConditions := append(i.conditions,
		AnyKnownRevision(),
		Eq(Status(), st.Running),
		Eq(Op(Pc()), i.op),
		IsCode(Pc()),
		Ge(StackSize(), st.MaxStackSize))
	return []Rule{{
		Name:      fmt.Sprintf("%v_with_not_enough_space%v", strings.ToLower(i.op.String()), i.name),
		Condition: And(localConditions...),
		Effect:    FailEffect(),
	}}
}

func tooFewElements(i instruction) []Rule {
	localConditions := append([]Condition{},
		AnyKnownRevision(),
		Eq(Status(), st.Running),
		Eq(Op(Pc()), i.op),
		IsCode(Pc()),
		Lt(StackSize(), i.pops))
	return []Rule{{
		Name:      fmt.Sprintf("%v_with_too_few_elements%v", strings.ToLower(i.op.String()), i.name),
		Condition: And(localConditions...),
		Effect:    FailEffect(),
	}}
}

// rulesFor instantiates the basic rules depending on the instruction info.
// any rule that cannot be expressed using this function must be implemented manually.
// This function subtracts i.staticGas from state.Gas and increases state.Pc by one,
// these two are always done before applying i.effect. This should be kept
// in mind when implementing the effects of new rules.
func rulesFor(i instruction) []Rule {
	res := []Rule{}
	if i.staticGas > 0 {
		res = append(res, tooLittleGas(i)...)
	}
	if i.pops > 0 {
		res = append(res, tooFewElements(i)...)
	}
	if i.pushes > i.pops {
		res = append(res, notEnoughSpace(i)...)
	}
	// Equivalent to StackSize() >= pops, but tests every depth up to
	// maxStackReach at its bound.
	stackLowerBounds := []Condition{}
	for n := i.pops; n <= max(i.pops, i.maxStackReach); n++ {
		stackLowerBounds = append(stackLowerBounds, Ge(StackSize(), n))
	}
	localConditions := append(i.conditions,
		Eq(Status(), st.Running),
		Eq(Op(Pc()), i.op),
		Ge(Gas(), i.staticGas),
		Or(stackLowerBounds...),
		Le(StackSize(), st.MaxStackSize-(max(i.pushes-i.pops, 0))),
	)

	if !slices.ContainsFunc(i.conditions, IsRevisionCondition) {
		localConditions = append(localConditions, AnyKnownRevision())
	}

	effect := i.effect
	if effect != FailEffect() {
		effect = Change(func(s *st.State) {
			s.Gas -= i.staticGas
			s.Pc++
			i.effect.Apply(s)
		})
	}

	res = append(res, Rule{
		Name:      fmt.Sprintf("%s_regular%v", strings.ToLower(i.op.String()), i.name),
		Condition: And(localConditions...),
		Parameter: i.parameters,
		Effect:    effect,
	})
	return res
}

// getRulesForAllCallTypes returns rules for CALL, CALLCODE, STATICCALL and DELEGATECALL
func getRulesForAllCallTypes() []Rule {
	// NOTE: this rule only covers Istanbul, Berlin and London cases in a coarse-grained way.
	// Follow-work is required to cover other revisions and situations,
	// as well as special cases currently covered in the effect function.
	res := []Rule{}
	for _, op := range []vm.OpCode{vm.CALL, vm.CALLCODE, vm.STATICCALL, vm.DELEGATECALL} {
		for rev := tosca.R07_Istanbul; rev <= NewestSupportedRevision; rev++ {
			for _, warm := range []bool{true, false} {
				for _, static := range []bool{true, false} {
					for _, zeroValue := range []bool{true, false} {
						if rev < tosca.R14_Prague {
							res = append(res, getRulesForCall(op, rev, warm, zeroValue, nil, static)...)
						} else {
							delegations := []DelegationDesignatorState{NoDelegationDesignation, WarmDelegationDesignation, ColdDelegationDesignation}
							for _, delegationDesignator := range delegations {
								res = append(res, getRulesForCall(op, rev, warm, zeroValue, &delegationDesignator, static)...)
							}
						}
					}
				}
			}
		}
	}

	return res
}

func getRulesForCall(
	op vm.OpCode,
	revision tosca.Revision,
	warm, zeroValue bool,
	delegationDesignator *DelegationDesignatorState,
	static bool,
) []Rule {

	var staticGas tosca.Gas
	var addressAccessCost tosca.Gas

	if revision == tosca.R07_Istanbul {
		staticGas = 700
		addressAccessCost = 0
	} else if revision >= tosca.R09_Berlin {
		staticGas = 0
		if warm {
			addressAccessCost = warmAccess
		} else {
			addressAccessCost = gasCostsOf(revision).coldAccountAccess
		}
	}

	var targetWarm Condition
	var warmColdString string
	if warm {
		warmColdString = "warm"
		targetWarm = IsAddressWarm(Param(1))
	} else {
		warmColdString = "cold"
		targetWarm = IsAddressCold(Param(1))
	}

	var staticCondition Condition
	var staticConditionName string
	if static {
		staticConditionName = "static"
		staticCondition = Eq(ReadOnly(), true)
	} else {
		staticConditionName = "not_static"
		staticCondition = Eq(ReadOnly(), false)
	}

	// default parameters, conditions and pops are for STATICCALL
	parameters := []Parameter{
		GasParameter{},
		AddressParameter{},
	}

	callConditions := []Condition{
		IsRevision(revision),
		targetWarm,
		staticCondition,
	}

	if delegationDesignator != nil {
		callConditions = append(callConditions, ConstraintDelegationDesignator(Param(1), *delegationDesignator))
	}

	var valueZeroCondition Condition
	var valueZeroConditionName string
	var name string
	pops := 6

	if op == vm.CALL || op == vm.CALLCODE {
		parameters = append(parameters, ValueParameter{})

		if zeroValue {
			valueZeroConditionName = "no_value"
			valueZeroCondition = Eq(ValueParam(2), NewU256(0))
		} else {
			valueZeroConditionName = "with_value"
			valueZeroCondition = Ne(ValueParam(2), NewU256(0))
		}

		callConditions = append(callConditions, valueZeroCondition)

		pops = 7
	}

	parameters = append(parameters,
		MemoryOffsetParameter{},
		SizeParameter{},
		MemoryOffsetParameter{},
		SizeParameter{},
	)

	name = strings.Join([]string{
		"", //<- start with _
		strings.ToLower(revision.String()),
		warmColdString,
		staticConditionName,
		valueZeroConditionName,
	}, "_")
	if delegationDesignator != nil {
		name += "_" + delegationDesignator.String()
	}
	name = strings.ReplaceAll(name, "__", "_")

	effect := Change(func(s *st.State) {
		callEffect(s, addressAccessCost, op)
	})
	if op == vm.CALL && static && !zeroValue {
		effect = FailEffect()
	}

	// Enumerates empty and non-empty targets, as funding an empty account
	// creates it, which costs extra. A delegating account is never empty.
	delegates := delegationDesignator != nil && *delegationDesignator != NoDelegationDesignation
	if op == vm.CALL && !static && !zeroValue && !delegates {
		callConditions = append(callConditions, Or(AccountIsEmpty(Param(1)), AccountIsNotEmpty(Param(1))))
	}

	// Whether the target is empty, and thus charged, is left to the effect.
	accountCreation := tosca.Gas(0)
	if op == vm.CALL && !static && !zeroValue {
		accountCreation = gasCostsOf(revision).accountCreationState
	}

	rules := []Rule{}
	for _, reservoir := range reservoirCases(accountCreation, 0) {
		rules = append(rules, rulesFor(instruction{
			op:         op,
			name:       name + reservoir.nameSuffix,
			staticGas:  staticGas,
			pops:       pops,
			pushes:     1,
			conditions: slices.Concat(callConditions, reservoir.conditions),
			parameters: parameters,
			effect:     effect,
		})...)
	}
	return rules
}

func callEffect(s *st.State, addrAccessCost tosca.Gas, op vm.OpCode) {

	gas := s.Stack.Pop()
	target := s.Stack.Pop()
	var value U256
	if op == vm.CALL || op == vm.CALLCODE {
		value = s.Stack.Pop()
	}

	argsOffset := s.Stack.Pop()
	argsSize := s.Stack.Pop()
	retOffset := s.Stack.Pop()
	retSize := s.Stack.Pop()

	// --- dynamic costs ---

	// Compute the memory expansion costs of this call.
	inputMemoryExpansionCost, argsOffset64, argsSize64 := s.Memory.ExpansionCosts(argsOffset, argsSize)
	outputMemoryExpansionCost, retOffset64, retSize64 := s.Memory.ExpansionCosts(retOffset, retSize)
	memoryExpansionCost := max(inputMemoryExpansionCost, outputMemoryExpansionCost)

	isValueZero := value.IsZero()

	// Compute the value transfer costs.
	positiveValueCost := tosca.Gas(0)
	if !isValueZero {
		positiveValueCost = gasCostsOf(s.Revision).callValueTransfer
	}

	// If an account is implicitly created, this costs extra.
	valueToEmptyAccountCost := tosca.Gas(0)
	accountCreationStateGas := tosca.Gas(0)
	if !isValueZero && s.Accounts.IsEmpty(target.Bytes20be()) && op != vm.CALLCODE {
		valueToEmptyAccountCost = gasCostsOf(s.Revision).callAccountCreation
		accountCreationStateGas = gasCostsOf(s.Revision).accountCreationState
	}

	// Apply costs releated to delegate designator.
	// see https://eips.ethereum.org/EIPS/eip-7702

	delegationDesignatorAccessCost := tosca.Gas(0)
	if s.Revision >= tosca.R14_Prague {
		targetCode := s.Accounts.GetCode(target.Bytes20be())
		delegateAddress, isDelegate := ParseDelegationDesignator(targetCode)
		if isDelegate {
			if s.Accounts.IsWarm(delegateAddress) {
				delegationDesignatorAccessCost = warmAccess
			} else {
				s.Accounts.MarkWarm(delegateAddress)
				delegationDesignatorAccessCost = gasCostsOf(s.Revision).coldAccountAccess
			}
		}
	}

	// Deduct the gas costs for this call, except the costs for the recursive call.
	dynamicGas, overflow := sumWithOverflow(
		memoryExpansionCost,
		positiveValueCost,
		valueToEmptyAccountCost,
		addrAccessCost,
		delegationDesignatorAccessCost,
	)
	if s.Gas < dynamicGas || overflow {
		s.Status = st.Failed
		return
	}
	s.Gas -= dynamicGas
	if !chargeStateGas(s, accountCreationStateGas) {
		s.Status = st.Failed
		return
	}

	if s.Revision >= tosca.R09_Berlin {
		s.Accounts.MarkWarm(target.Bytes20be())
	}

	// Grow the memory for which gas has just been deducted.
	s.Memory.Grow(argsOffset64, argsSize64)
	s.Memory.Grow(retOffset64, retSize64)

	// Compute the gas provided to the nested call.
	limit := s.Gas - s.Gas/64
	endowment := limit
	if gas.IsUint64() && gas.Uint64() < uint64(endowment) {
		endowment = tosca.Gas(gas.Uint64())
	}

	// If value is transferred, a stipend is granted.
	stipend := tosca.Gas(0)
	if !isValueZero {
		stipend = callStipend
	}
	s.Gas += stipend

	// Read the input from the call from memory.
	input := s.Memory.Read(argsOffset64, argsSize64)

	// --- call execution ---

	// Check that the caller has enough balance to transfer the requested value.
	if !isValueZero {
		balance := s.Accounts.GetBalance(s.CallContext.AccountAddress)
		if balance.Lt(value) {
			refundStateGas(s, accountCreationStateGas)
			s.Stack.Push(NewU256(0))
			s.LastCallReturnData = Bytes{}
			return
		}
	}

	sender := s.CallContext.AccountAddress
	recipient := target.Bytes20be()
	codeAddress := target.Bytes20be()
	// In a static context all calls are static calls.
	kind := tosca.Call
	if op == vm.DELEGATECALL {
		kind = tosca.DelegateCall
		sender = s.CallContext.CallerAddress
		recipient = s.CallContext.AccountAddress
		value = s.CallContext.Value
	}
	if op == vm.CALLCODE {
		kind = tosca.CallCode
		sender = s.CallContext.AccountAddress
		recipient = s.CallContext.AccountAddress
	}

	if (s.ReadOnly && op == vm.CALL) || op == vm.STATICCALL {
		kind = tosca.StaticCall
	}

	// Execute the call.
	res := s.CallJournal.Call(kind, tosca.CallParameters{
		Sender:      sender,
		Recipient:   recipient,
		Value:       value.Bytes32be(),
		Gas:         endowment + stipend,
		StateGas:    max(0, s.StateGas),
		Input:       input,
		CodeAddress: codeAddress,
	})

	// Process the result.
	if retSize64 > 0 {
		output := res.Output
		if len(output) > int(retSize64) {
			output = output[0:retSize64]
		}
		s.Memory.Write(output, retOffset64)
	}

	s.Gas -= endowment + stipend - res.GasLeft // < the costs for the code execution
	absorbStateGas(s, res.StateGasCharged)
	s.GasRefund += res.GasRefund
	s.LastCallReturnData = NewBytes(res.Output)
	if res.Success {
		s.Stack.Push(NewU256(1))
	} else {
		refundStateGas(s, accountCreationStateGas)
		s.Stack.Push(NewU256(0))
	}
}

func sumWithOverflow[T constraints.Integer](values ...T) (T, bool) {
	res := T(0)
	for _, cur := range values {
		next := res + cur
		if next < res {
			return 0, true
		}
		res = next
	}
	return res, false
}
