// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package sfvm

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCallChecksBalances(t *testing.T) {
	ctrl := gomock.NewController(t)
	runContext := tosca.NewMockRunContext(ctrl)

	source := tosca.Address{1}
	target := tosca.Address{2}
	ctxt := context{
		params: tosca.Parameters{
			Recipient: source,
		},
		context: runContext,
		stack:   NewStack(),
		memory:  NewMemory(),
		gas:     1 << 20,
	}

	// Prepare stack arguments.
	ctxt.stack.stackPointer = 7
	ctxt.stack.data[4].Set(uint256.NewInt(1)) // < the value to be transferred
	ctxt.stack.data[5].SetBytes(target[:])    // < the target address for the call

	// The target account should exist and the source account without funds.
	runContext.EXPECT().GetNonce(target).Return(uint64(1))
	runContext.EXPECT().GetBalance(source).Return(tosca.Value{})

	err := opCall(&ctxt)
	if err != nil {
		t.Errorf("opCall failed: %v", err)
	}

	if want, got := 1, ctxt.stack.len(); want != got {
		t.Fatalf("unexpected stack size, wanted %d, got %d", want, got)
	}

	if want, got := *uint256.NewInt(0), ctxt.stack.data[0]; want != got {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}
}

func TestCreateChecksBalance(t *testing.T) {
	ctrl := gomock.NewController(t)
	runContext := tosca.NewMockRunContext(ctrl)

	source := tosca.Address{1}
	ctxt := context{
		params: tosca.Parameters{
			Recipient: source,
		},
		context: runContext,
		stack:   NewStack(),
		memory:  NewMemory(),
		gas:     1 << 20,
	}

	// Prepare stack arguments.
	ctxt.stack.stackPointer = 3
	ctxt.stack.data[2].Set(uint256.NewInt(1)) // < the value to be transferred

	// The source account should have enough funds.
	runContext.EXPECT().GetBalance(source).Return(tosca.Value{})

	err := genericCreate(&ctxt, tosca.Create)
	if err != nil {
		t.Errorf("opCreate failed: %v", err)
	}
	if want, got := 1, ctxt.stack.len(); want != got {
		t.Fatalf("unexpected stack size, wanted %d, got %d", want, got)
	}
	if want, got := *uint256.NewInt(0), ctxt.stack.data[0]; want != got {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}
}

func TestPush_PushingDataLongerThanCodeUsesZeroPadding(t *testing.T) {
	pushes := make(map[int]func(*context), 32)
	pushes[1] = opPush1
	pushes[2] = opPush2
	for i := 3; i <= 32; i++ {
		pushes[i] = func(c *context) { opPush(c, i) }
	}

	for expectedBytes, push := range pushes {
		for _, providedBytes := range []int{0, expectedBytes / 2, expectedBytes - 1} {
			t.Run(fmt.Sprintf("Push%d with %d data bytes", expectedBytes, providedBytes), func(t *testing.T) {
				code := []byte{byte(vm.PUSH0) + byte(expectedBytes)} // PUSHX
				for range providedBytes {
					code = append(code, byte(0xFF))
				}

				ctxt := context{
					stack: NewStack(),
					code:  code,
				}

				// push random data to ensure that all bytes are overwritten by the push operation
				ctxt.stack.push(uint256.NewInt(0).SetBytes(bytes.Repeat([]byte{0xAA}, 32)))
				ctxt.stack.pop()

				push(&ctxt)

				expected := bytes.Repeat([]byte{0xFF}, providedBytes)
				// the missing bytes need to be replaced with zero
				expected = append(expected, bytes.Repeat([]byte{0x00}, expectedBytes-providedBytes)...)

				if expected := uint256.NewInt(0).SetBytes(expected); !ctxt.stack.peek().Eq(expected) {
					t.Errorf("unexpected value on top of stack, wanted %v, got %v", expected, ctxt.stack.peek())
				}
			})
		}
	}
}

func TestPush_DifferentPushSizesPushCorrectValues(t *testing.T) {
	pushes := make(map[int]func(*context), 32)
	pushes[1] = opPush1
	pushes[2] = opPush2
	for i := 3; i <= 32; i++ {
		pushes[i] = func(c *context) { opPush(c, i) }
	}

	data := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
		0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10,
		0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
		0x19, 0x1A, 0x1B, 0x1C, 0x1D, 0x1E, 0x1F, 0x20,
	}

	for count, push := range pushes {
		ctxt := context{
			stack: NewStack(),
			code:  append([]byte{byte(vm.PUSH0) + byte(count)}, data...),
		}
		push(&ctxt)
		expected := uint256.NewInt(0).SetBytes(append(bytes.Repeat([]byte{0}, 32-count), data[:count]...))

		if !ctxt.stack.peek().Eq(expected) {
			t.Fatalf("unexpected value on top of stack for push%d, wanted %v, got %v",
				count, expected, ctxt.stack.peek())
		}
	}
}

func TestPush_StartingFromShanghaiPush0PushesZero(t *testing.T) {
	tests := map[string]struct {
		revision      tosca.Revision
		expectedError error
	}{
		"pre-shanghai": {
			revision:      tosca.R11_Paris,
			expectedError: errInvalidRevision,
		},
		"shanghai": {
			revision:      tosca.R12_Shanghai,
			expectedError: nil,
		},
		"post-shanghai": {
			revision:      tosca.R13_Cancun,
			expectedError: nil,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := context{
				params: tosca.Parameters{
					BlockParameters: tosca.BlockParameters{
						Revision: test.revision,
					},
				},
				stack: NewStack(),
			}

			err := opPush0(&ctxt)
			if !errors.Is(err, test.expectedError) {
				t.Fatalf("unexpected return, wanted %v, got %v", test.expectedError, err)
			}

			if err == nil && !ctxt.stack.peek().Eq(uint256.NewInt(0)) {
				t.Fatalf("unexpected value on top of stack, wanted %v, got %v", uint256.NewInt(0), ctxt.stack.peek())
			}

			if err == nil && ctxt.stack.len() != 1 {
				t.Fatalf("unexpected stack size")
			}
		})
	}
}

func TestInstructions_DupXDuplicatesStackValuesCorrectly(t *testing.T) {
	ctxt := context{
		stack: NewStack(),
	}

	for dupDistance := 1; dupDistance <= 16; dupDistance++ {
		for i := range 16 {
			ctxt.stack.push(uint256.NewInt(uint64(16 - i)))
		}

		opDup(&ctxt, dupDistance)

		popAndAssertEqual(t, ctxt.stack, dupDistance)
		for stackIdx := 1; stackIdx <= 16; stackIdx++ {
			popAndAssertEqual(t, ctxt.stack, stackIdx)
		}

		if ctxt.stack.len() != 0 {
			t.Fatalf("unexpected stack size after pops, wanted 0, got %d", ctxt.stack.len())
		}
	}
}

func TestInstructions_SwapXExchangesStackValuesCorrectly(t *testing.T) {
	ctxt := context{
		stack: NewStack(),
	}

	for swapDistance := 1; swapDistance <= 16; swapDistance++ {
		for i := range 16 {
			ctxt.stack.push(uint256.NewInt(uint64(16 - i)))
		}
		// Push top to be swapped
		ctxt.stack.push(uint256.NewInt(42))

		opSwap(&ctxt, swapDistance)

		popAndAssertEqual(t, ctxt.stack, swapDistance)
		for stackIdx := 1; stackIdx <= 16; stackIdx++ {
			if swapDistance == stackIdx {
				popAndAssertEqual(t, ctxt.stack, 42)
			} else {
				popAndAssertEqual(t, ctxt.stack, stackIdx)
			}
		}

		if ctxt.stack.len() != 0 {
			t.Fatalf("unexpected stack size after pops, wanted 0, got %d", ctxt.stack.len())
		}
	}
}

func TestImmediateStackOps_AddressTheStackPositionEncodedInTheirOperand(t *testing.T) {
	tests := map[string]struct {
		op      vm.OpCode
		operand byte
		want    []uint64 // < the expected stack content from the top down
	}{
		"dupn duplicates the addressed position": {
			// The operand 0x80 addresses a depth of 17.
			op: vm.DUPN, operand: 0x80,
			want: []uint64{0, 17, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18},
		},
		"swapn swaps the top with the addressed position": {
			// The operand 0x80 addresses the 18th element.
			op: vm.SWAPN, operand: 0x80,
			want: []uint64{0, 18, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 1},
		},
		"exchange swaps the two addressed positions": {
			// The operand 0x8e addresses the positions 2 and 3 from the top.
			op: vm.EXCHANGE, operand: 0x8e,
			want: []uint64{0, 1, 3, 2, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.params.Revision = tosca.R16_Amsterdam
			// Executing the operand as DUP1 or DUP15, or skipping the PUSH0,
			// would alter the stack.
			ctxt.code = tosca.Code{byte(test.op), test.operand, byte(vm.PUSH0)}
			for i := 18; i >= 1; i-- {
				ctxt.stack.push(uint256.NewInt(uint64(i)))
			}

			if _, err := steps(&ctxt, false); err != nil {
				t.Fatalf("execution failed: %v", err)
			}

			got := make([]uint64, ctxt.stack.len())
			for i := range got {
				got[i] = ctxt.stack.peekN(i).Uint64()
			}
			if !slices.Equal(test.want, got) {
				t.Errorf("unexpected stack, wanted %v, got %v", test.want, got)
			}
		})
	}
}

func TestImmediateStackOps_MissingOperandReadsAsZero(t *testing.T) {
	ctxt := getEmptyContext()
	ctxt.params.Revision = tosca.R16_Amsterdam
	ctxt.code = tosca.Code{byte(vm.DUPN)}
	ctxt.stack.stackPointer = minStackSizeForImmediate(vm.DUPN, 0)

	if err := opDupN(&ctxt); err != nil {
		t.Fatalf("execution failed: %v", err)
	}
	if want, got := int32(1), ctxt.pc; want != got {
		t.Errorf("unexpected program counter, wanted %d, got %d", want, got)
	}
}

func TestImmediateStackOps_FailForInadmissibleOperandsAndShallowStacks(t *testing.T) {
	ops := map[vm.OpCode]func(*context) error{
		vm.DUPN:     opDupN,
		vm.SWAPN:    opSwapN,
		vm.EXCHANGE: opExchange,
	}

	for op, run := range ops {
		t.Run(op.String(), func(t *testing.T) {
			tooShallow := minStackSizeForImmediate(op, 0) - 1
			tests := map[string]struct {
				revision  tosca.Revision
				operand   byte
				stackSize int
				wantErr   error
			}{
				"before amsterdam": {tosca.R15_Osaka, 0, 1024, errInvalidRevision},
				// 127 is invalid for DUPN, SWAPN and EXCHANGE alike.
				"inadmissible operand": {tosca.R16_Amsterdam, 127, 1024, errInvalidOpCode},
				"stack too shallow":    {tosca.R16_Amsterdam, 0, tooShallow, errStackUnderflow},
			}

			for name, test := range tests {
				t.Run(name, func(t *testing.T) {
					ctxt := getEmptyContext()
					ctxt.params.Revision = test.revision
					ctxt.code = tosca.Code{byte(op), test.operand}
					ctxt.stack.stackPointer = test.stackSize

					if want, got := test.wantErr, run(&ctxt); want != got {
						t.Errorf("unexpected error, wanted %v, got %v", want, got)
					}
					if want, got := int32(0), ctxt.pc; want != got {
						t.Errorf("a failing instruction must not consume its operand")
					}
				})
			}
		})
	}
}

func TestInstructions_CallDataOperationsReadParameterInput(t *testing.T) {
	data := tosca.Data{
		0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
		0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F,
		0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17,
		0x18, 0x19, 0x1A, 0x1B, 0x1C, 0x1D, 0x1E, 0x1F,
	}
	zero := []byte{0}

	tests := map[string]struct {
		offset   uint64
		expected []byte
	}{
		"base case": {
			offset:   0,
			expected: data,
		},
		"offset in data": {
			offset:   24,
			expected: append(data[24:], bytes.Repeat(zero, 24)...),
		},
		"offset out of data": {
			offset:   48,
			expected: bytes.Repeat(zero, 32),
		},
	}

	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			ctxt := context{
				params: tosca.Parameters{
					Input: data,
				},
				stack:  NewStack(),
				memory: NewMemory(),
			}

			// Test callDatasize
			opCallDatasize(&ctxt)
			popAndAssertEqual(t, ctxt.stack, len(data))

			// Test callDatacopy
			ctxt.stack.push(uint256.NewInt(test.offset)) // offset
			opCallDataload(&ctxt)

			if want, got := uint256.NewInt(0).SetBytes(test.expected), ctxt.stack.pop(); !want.Eq(got) {
				t.Fatalf("unexpected value on top of stack after callDataload, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_BalanceOperations(t *testing.T) {
	selfAddress := tosca.Address{1}
	otherAddress := tosca.Address{2}
	selfBalance := tosca.Value{5}
	otherBalance := tosca.Value{10}

	ctrl := gomock.NewController(t)
	runContext := tosca.NewMockRunContext(ctrl)
	runContext.EXPECT().GetBalance(selfAddress).Return(selfBalance)
	runContext.EXPECT().GetBalance(otherAddress).Return(otherBalance)

	ctxt := &context{
		params: tosca.Parameters{
			Recipient: selfAddress,
		},
		context: runContext,
		stack:   NewStack(),
	}

	// Test balance of self
	opSelfbalance(ctxt)
	if want, got := uint256.NewInt(0).SetBytes(selfBalance[:]), ctxt.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected self balance on top of stack, wanted %v, got %v", want, got)
	}

	// Test balance of other
	ctxt.stack.push(uint256.NewInt(0).SetBytes(otherAddress[:]))
	err := opBalance(ctxt)
	if err != nil {
		t.Fatalf("opBalance failed: %v", err)
	}
	if want, got := uint256.NewInt(0).SetBytes(otherBalance[:]), ctxt.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected other balance on top of stack, wanted %v, got %v", want, got)
	}
}

func TestInstructions_ParameterValuesArePushedCorrectly(t *testing.T) {
	params := tosca.Parameters{
		ChainID:     tosca.Word{1},
		BlockNumber: 2,
		Timestamp:   3,
		Coinbase:    tosca.Address{4},
		GasLimit:    tosca.Gas(5),
		PrevRandao:  tosca.Hash{6},
		BaseFee:     tosca.Value{7},
		BlobBaseFee: tosca.Value{8},
		Revision:    tosca.R13_Cancun,
		Origin:      tosca.Address{9},
		GasPrice:    tosca.Value{10},
		Recipient:   tosca.Address{13},
		Sender:      tosca.Address{14},
		Input:       tosca.Data{15},
		Value:       tosca.Value{16},
		Code:        tosca.Code{17},
	}
	tests := map[string]struct {
		operation func(*context)
		expected  uint256.Int
	}{
		"chainid": {
			operation: opChainId,
			expected:  *uint256.NewInt(0).SetBytes(params.ChainID[:]),
		},
		"blocknumber": {
			operation: opNumber,
			expected:  *uint256.NewInt(uint64(params.BlockNumber)),
		},
		"timestamp": {
			operation: opTimestamp,
			expected:  *uint256.NewInt(uint64(params.Timestamp)),
		},
		"coinbase": {
			operation: opCoinbase,
			expected:  *uint256.NewInt(0).SetBytes(params.Coinbase[:]),
		},
		"gaslimit": {
			operation: opGasLimit,
			expected:  *uint256.NewInt(uint64(params.GasLimit)),
		},
		"prevrandao": {
			operation: opPrevRandao,
			expected:  *uint256.NewInt(0).SetBytes(params.PrevRandao[:]),
		},
		"basefee": {
			operation: func(ctx *context) {
				err := opBaseFee(ctx)
				if err != nil {
					t.Fatalf("opBaseFee failed: %v", err)
				}
			},
			expected: *uint256.NewInt(0).SetBytes(params.BaseFee[:]),
		},
		"blobbasefee": {
			operation: func(ctx *context) {
				err := opBlobBaseFee(ctx)
				if err != nil {
					t.Fatalf("opBlobBaseFee failed: %v", err)
				}
			},
			expected: *uint256.NewInt(0).SetBytes(params.BlobBaseFee[:]),
		},
		"origin": {
			operation: opOrigin,
			expected:  *uint256.NewInt(0).SetBytes(params.Origin[:]),
		},
		"gasprice": {
			operation: opGasPrice,
			expected:  *uint256.NewInt(0).SetBytes(params.GasPrice[:]),
		},
		"recipient": {
			operation: opAddress,
			expected:  *uint256.NewInt(0).SetBytes(params.Recipient[:]),
		},
		"sender": {
			operation: opCaller,
			expected:  *uint256.NewInt(0).SetBytes(params.Sender[:]),
		},
		"calldatasize": {
			operation: opCallDatasize,
			expected:  *uint256.NewInt(uint64(len(params.Input))),
		},
		"callvalue": {
			operation: opCallvalue,
			expected:  *uint256.NewInt(0).SetBytes(params.Value[:]),
		},
		"codesize": {
			operation: opCodeSize,
			expected:  *uint256.NewInt(uint64(len(params.Code))),
		},
		"pc": {
			operation: opPc,
			expected:  *uint256.NewInt(18),
		},
		"gas": {
			operation: opGas,
			expected:  *uint256.NewInt(19),
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := context{
				params: params,
				stack:  NewStack(),
				pc:     18,
				gas:    19,
			}
			test.operation(&ctxt)
			if want, got := &test.expected, ctxt.stack.peek(); !want.Eq(got) {
				t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_BinaryOperationsPushTheCorrectValues(t *testing.T) {
	tests := map[string]struct {
		operation func(*context)
		expected  uint256.Int
	}{
		"signExtend": {
			operation: opSignExtend,
			expected:  *uint256.NewInt(1),
		},
		"byte": {
			operation: opByte,
			expected:  *uint256.NewInt(0),
		},
		"and": {
			operation: opAnd,
			expected:  *uint256.NewInt(0),
		},
		"or": {
			operation: opOr,
			expected:  *uint256.NewInt(3),
		},
		"xor": {
			operation: opXor,
			expected:  *uint256.NewInt(3),
		},
		"add": {
			operation: opAdd,
			expected:  *uint256.NewInt(3),
		},
		"sub": {
			operation: opSub,
			expected:  *uint256.NewInt(1),
		},
		"mul": {
			operation: opMul,
			expected:  *uint256.NewInt(2),
		},
		"div": {
			operation: opDiv,
			expected:  *uint256.NewInt(2),
		},
		"sdiv": {
			operation: opSDiv,
			expected:  *uint256.NewInt(2),
		},
		"mod": {
			operation: opMod,
			expected:  *uint256.NewInt(0),
		},
		"smod": {
			operation: opSMod,
			expected:  *uint256.NewInt(0),
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := context{
				stack: NewStack(),
			}

			ctxt.stack.push(uint256.NewInt(1))
			ctxt.stack.push(uint256.NewInt(2))

			test.operation(&ctxt)
			if want, got := &test.expected, ctxt.stack.peek(); !want.Eq(got) {
				t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_TernaryOperationsPushTheCorrectValues(t *testing.T) {
	tests := map[string]struct {
		operation func(*context)
		expected  uint256.Int
	}{
		"addmod": {
			operation: opAddMod,
			expected:  *uint256.NewInt(0),
		},
		"mulmod": {
			operation: opMulMod,
			expected:  *uint256.NewInt(0),
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := context{
				stack: NewStack(),
			}

			ctxt.stack.push(uint256.NewInt(1))
			ctxt.stack.push(uint256.NewInt(2))
			ctxt.stack.push(uint256.NewInt(3))

			test.operation(&ctxt)
			if want, got := &test.expected, ctxt.stack.peek(); !want.Eq(got) {
				t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_ModularOperationsUseAllThreeOperands(t *testing.T) {
	// top of stack first: a = 10, b = 7, n = 11
	tests := map[string]struct {
		operation func(*context)
		expected  uint64
	}{
		"addmod": {operation: opAddMod, expected: (10 + 7) % 11},
		"mulmod": {operation: opMulMod, expected: (10 * 7) % 11},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			require := require.New(t)
			ctxt := context{stack: fillStack(*uint256.NewInt(10), *uint256.NewInt(7), *uint256.NewInt(11))}

			test.operation(&ctxt)

			require.Equal(uint256.NewInt(test.expected), ctxt.stack.peek())
		})
	}
}

func TestInstructions_ByteAndSignExtendUseTheTopAsIndex(t *testing.T) {
	// top of stack first
	tests := map[string]struct {
		operation func(*context)
		stack     *stack
		expected  *uint256.Int
	}{
		"byte selects the indexed byte of the value": {
			operation: opByte,
			stack:     fillStack(*uint256.NewInt(31), *uint256.NewInt(0x1234)),
			expected:  uint256.NewInt(0x34),
		},
		"signextend extends from the indexed byte": {
			operation: opSignExtend,
			stack:     fillStack(*uint256.NewInt(0), *uint256.NewInt(0xff)),
			expected:  new(uint256.Int).SetAllOne(),
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			require := require.New(t)
			ctxt := context{stack: test.stack}

			test.operation(&ctxt)

			require.Equal(test.expected, ctxt.stack.peek())
		})
	}
}

func TestInstructions_NotNegatesInput(t *testing.T) {
	ctxt := context{
		stack: NewStack(),
	}

	ctxt.stack.push(uint256.NewInt(0x0F0F))
	opNot(&ctxt)
	expected := uint256.NewInt(0).SetBytes(append(bytes.Repeat([]byte{0xFF}, 32-2), []byte{0xF0, 0xF0}...))
	if got := ctxt.stack.pop(); !expected.Eq(got) {
		t.Fatalf("unexpected value on top of stack after NOT, wanted %v, got %v", expected, got)
	}
}

func TestBlobHash_PushesCorrectValueOnStack(t *testing.T) {
	hash := tosca.Hash{1}

	tests := map[string]struct {
		setup func(*tosca.Parameters, *stack)
		want  tosca.Hash
	}{
		"regular": {
			setup: func(params *tosca.Parameters, stack *stack) {
				stack.push(uint256.NewInt(0))
				params.BlobHashes = []tosca.Hash{hash}
			},
			want: hash,
		},
		"no-hashes": {
			setup: func(params *tosca.Parameters, stack *stack) {
				stack.push(uint256.NewInt(0))
			},
			want: tosca.Hash{},
		},
		"target-non-existent": {
			setup: func(params *tosca.Parameters, stack *stack) {
				stack.push(uint256.NewInt(1))
			},
			want: tosca.Hash{},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {

			ctxt := context{
				stack: NewStack(),
			}
			ctxt.params.Revision = tosca.R13_Cancun
			test.setup(&ctxt.params, ctxt.stack)

			err := opBlobHash(&ctxt)
			if err != nil {
				t.Fatalf("unexpected return: %v", err)
			}
			if want, got := test.want, ctxt.stack.data[0]; tosca.Hash(got.Bytes32()) != want {
				t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestBlobBaseFee_ReturnsErrorWhenCalledWithUnsupportedRevision(t *testing.T) {
	ctxt := context{
		stack: NewStack(),
	}
	ctxt.params.Revision = tosca.R12_Shanghai

	err := opBlobBaseFee(&ctxt)
	if want, got := errInvalidRevision, err; want != got {
		t.Fatalf("unexpected return, wanted %v, got %v", want, got)
	}
}

func TestSlotNum_PushesTheSlotOfTheBlock(t *testing.T) {
	ctxt := getEmptyContext()
	ctxt.params.Revision = tosca.R16_Amsterdam
	ctxt.params.SlotNumber = 42

	if err := opSlotNum(&ctxt); err != nil {
		t.Fatalf("execution failed: %v", err)
	}
	if want, got := uint64(42), ctxt.stack.peek().Uint64(); want != got {
		t.Errorf("unexpected slot number, wanted %d, got %d", want, got)
	}
}

func TestSlotNum_IsNotAvailableBeforeAmsterdam(t *testing.T) {
	ctxt := getEmptyContext()
	ctxt.params.Revision = tosca.R15_Osaka

	if want, got := errInvalidRevision, opSlotNum(&ctxt); want != got {
		t.Errorf("unexpected error, wanted %v, got %v", want, got)
	}
}

func TestCreateShanghaiInitCodeSize(t *testing.T) {
	maxInitCodeSize := uint64(49152)
	maxInitCodeSizeAmsterdam := uint64(2 * maxCodeSizeEIP7954)
	tests := map[string]struct {
		revision       tosca.Revision
		init_code_size uint64
		expecedErr     error
	}{
		"paris-0-running": {
			revision:       tosca.R11_Paris,
			init_code_size: 0,
		},
		"paris-1-running": {
			revision:       tosca.R11_Paris,
			init_code_size: 1,
		},
		"paris-2k-running": {
			revision:       tosca.R11_Paris,
			init_code_size: 2000,
		},
		"paris-max-1-running": {
			revision:       tosca.R11_Paris,
			init_code_size: maxInitCodeSize - 1,
		},
		"paris-max-running": {
			revision:       tosca.R11_Paris,
			init_code_size: maxInitCodeSize,
		},
		"paris-max+1-running": {
			revision:       tosca.R11_Paris,
			init_code_size: maxInitCodeSize + 1,
		},
		"paris-100k-running": {
			revision:       tosca.R11_Paris,
			init_code_size: 100000,
		},
		"paris-maxuint64-running": {
			revision:       tosca.R11_Paris,
			init_code_size: math.MaxUint64,
			expecedErr:     errOverflow,
		},

		"shanghai-0-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: 0,
		},
		"shanghai-1-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: 1,
		},
		"shanghai-2k-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: 2000,
		},
		"shanghai-max-1-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: maxInitCodeSize - 1,
		},
		"shanghai-max-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: maxInitCodeSize,
		},
		"shanghai-max+1-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: maxInitCodeSize + 1,
			expecedErr:     errInitCodeTooLarge,
		},
		"shanghai-100k-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: 100000,
			expecedErr:     errInitCodeTooLarge,
		},
		"shanghai-maxuint64-running": {
			revision:       tosca.R12_Shanghai,
			init_code_size: math.MaxUint64,
			expecedErr:     errOverflow,
		},

		"amsterdam-shanghai-max+1-running": {
			revision:       tosca.R16_Amsterdam,
			init_code_size: maxInitCodeSize + 1,
		},
		"amsterdam-100k-running": {
			revision:       tosca.R16_Amsterdam,
			init_code_size: 100000,
		},
		"amsterdam-max-running": {
			revision:       tosca.R16_Amsterdam,
			init_code_size: maxInitCodeSizeAmsterdam,
		},
		"amsterdam-max+1-running": {
			revision:       tosca.R16_Amsterdam,
			init_code_size: maxInitCodeSizeAmsterdam + 1,
			expecedErr:     errInitCodeTooLarge,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			runContext := tosca.NewMockRunContext(ctrl)

			source := tosca.Address{1}
			ctxt := context{
				params: tosca.Parameters{
					BlockParameters: tosca.BlockParameters{
						Revision: test.revision,
					},
					Recipient: source,
				},
				context: runContext,
				stack:   NewStack(),
				memory:  NewMemory(),
				gas:     100_000,
				// Covers the account creation since Amsterdam.
				stateGas: AccountCreationStateCostAmsterdam,
			}

			// Prepare stack arguments.
			ctxt.stack.push(uint256.NewInt(test.init_code_size))
			ctxt.stack.push(uint256.NewInt(0))
			ctxt.stack.push(uint256.NewInt(0))

			if test.expecedErr == nil {
				runContext.EXPECT().Call(tosca.Create, gomock.Any()).Return(tosca.CallResult{}, nil)
			}
			// Since Amsterdam, the account creation depends on the destination.
			runContext.EXPECT().GetNonce(gomock.Any()).AnyTimes()
			runContext.EXPECT().GetBalance(gomock.Any()).AnyTimes()
			runContext.EXPECT().GetCodeSize(gomock.Any()).AnyTimes()

			err := genericCreate(&ctxt, tosca.Create)
			if want, got := test.expecedErr, err; want != got {
				t.Fatalf("unexpected return, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestCreateShanghaiDeploymentCost(t *testing.T) {
	tests := []struct {
		revision     tosca.Revision
		initCodeSize uint64
	}{
		// gas cost from evm.codes
		{tosca.R11_Paris, 0},
		{tosca.R11_Paris, 1},
		{tosca.R11_Paris, 2000},
		{tosca.R11_Paris, 49152},

		{tosca.R12_Shanghai, 0},
		{tosca.R12_Shanghai, 1},
		{tosca.R12_Shanghai, 2000},
		{tosca.R12_Shanghai, 49152},
	}

	dynamicCost := func(revision tosca.Revision, size uint64) uint64 {
		words := tosca.SizeInWords(size)
		// prevent overflow just like geth does
		if size > maxMemoryExpansionSize {
			return math.MaxInt64
		}
		memoryExpansionCost := (words*words)/512 + 3*words
		if revision >= tosca.R12_Shanghai {
			return 2*words + memoryExpansionCost
		}
		return memoryExpansionCost
	}

	for _, test := range tests {
		ctrl := gomock.NewController(t)
		runContext := tosca.NewMockRunContext(ctrl)

		cost := dynamicCost(test.revision, test.initCodeSize)

		source := tosca.Address{1}
		ctxt := context{
			params: tosca.Parameters{
				BlockParameters: tosca.BlockParameters{
					Revision: test.revision,
				},
				Recipient: source,
			},
			context: runContext,
			stack:   NewStack(),
			memory:  NewMemory(),
			gas:     tosca.Gas(cost),
		}

		// Prepare stack arguments.
		ctxt.stack.push(uint256.NewInt(test.initCodeSize))
		ctxt.stack.push(uint256.NewInt(0))
		ctxt.stack.push(uint256.NewInt(0))

		runContext.EXPECT().Call(tosca.Create, gomock.Any()).Return(tosca.CallResult{}, nil)

		err := genericCreate(&ctxt, tosca.Create)
		if err != nil {
			t.Errorf("opCreate failed: %v", err)
		}
		if ctxt.gas != 0 {
			t.Errorf("unexpected gas cost, wanted %d, got %d", cost, cost-uint64(ctxt.gas))
		}
	}
}

func TestTransientStorageOperations(t *testing.T) {
	address := tosca.Address{}
	_, _ = rand.Read(address[:])
	key := tosca.Key{}
	_, _ = rand.Read(key[:])
	value := tosca.Word{}
	_, _ = rand.Read(value[:])

	tests := map[string]struct {
		op       func(*context) error
		setup    func(*tosca.MockRunContext)
		stack    []uint256.Int
		revision tosca.Revision
		err      error
	}{
		"tload-regular": {
			op: opTload,
			setup: func(runContext *tosca.MockRunContext) {
				runContext.EXPECT().GetTransientStorage(address, key).Return(tosca.Word{})
			},
			stack: []uint256.Int{
				*new(uint256.Int).SetBytes(key[:]),
			},
			revision: tosca.R13_Cancun,
		},
		"tload-old-revision": {
			op:       opTload,
			revision: tosca.R11_Paris,
			err:      errInvalidRevision,
		},
		"tstore-regular": {
			op: opTstore,
			setup: func(runContext *tosca.MockRunContext) {
				runContext.EXPECT().SetTransientStorage(address, key, value)
			},
			stack: []uint256.Int{
				*new(uint256.Int).SetBytes(key[:]),
				*new(uint256.Int).SetBytes(value[:]),
			},
			revision: tosca.R13_Cancun,
		},
		"tstore-old-revision": {
			op:       opTstore,
			revision: tosca.R11_Paris,
			err:      errInvalidRevision,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctxt := context{
				params: tosca.Parameters{
					BlockParameters: tosca.BlockParameters{
						Revision: test.revision,
					},
					Recipient: tosca.Address{1},
				},
				stack: NewStack(),
			}
			if test.setup != nil {
				runContext := tosca.NewMockRunContext(ctrl)
				test.setup(runContext)
				ctxt.context = runContext
			}
			ctxt.stack = fillStack(test.stack...)
			ctxt.params.Recipient = address

			err := test.op(&ctxt)
			if want, got := test.err, err; want != got {
				t.Fatalf("unexpected return, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestGenericDataCopy_CopiesDataIntoMemoryAndPadsExcessWithZeroes(t *testing.T) {

	testBuffer := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}

	ctxt := getEmptyContext()
	ctxt.stack = fillStack(
		*uint256.NewInt(0),  // memory offset
		*uint256.NewInt(0),  // data offset
		*uint256.NewInt(15), // size
	)

	err := genericDataCopy(&ctxt, func() []byte { return testBuffer })
	if err != nil {
		t.Fatalf("genericDataCopy failed: %v", err)
	}

	// 15 bytes read, expanded to 32 bytes: 0-14 are copied, 15-31 are zeroed.
	expected := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 31: 0}
	if want, got := expected[:], ctxt.memory.store; !bytes.Equal(want, got) {
		t.Errorf("unexpected memory, wanted %v, got %v", want, got)
	}
}

func TestGenericDataCopy_ReturnsErrorOn(t *testing.T) {
	testBuffer := make([]byte, 1024)
	size := *uint256.NewInt(10)

	tests := map[string]struct {
		memOffset     uint256.Int
		gas           tosca.Gas
		expectedError error
	}{
		"not enough gas": {
			memOffset:     *uint256.NewInt(10),
			gas:           1,
			expectedError: errOutOfGas,
		},

		"expansion failure": {
			memOffset:     *uint256.NewInt(math.MaxUint64),
			gas:           1 << 32,
			expectedError: errOverflow,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {

			ctxt := getEmptyContext()
			ctxt.gas = test.gas
			ctxt.stack = fillStack(
				test.memOffset,
				*uint256.NewInt(0), // data offset
				size,
			)

			err := genericDataCopy(&ctxt, func() []byte { return testBuffer })
			if want, got := test.expectedError, err; want != got {
				t.Fatalf("unexpected return, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestGetAccountAndStorageAccessCost_RespondWithProperGasPrice(t *testing.T) {
	account, storage := getAccountAccessCost, getStorageAccessCost
	berlin, amsterdam := tosca.R09_Berlin, tosca.R16_Amsterdam
	warm, cold := tosca.WarmAccess, tosca.ColdAccess
	tests := map[string]struct {
		cost       func(tosca.Revision, tosca.AccessStatus) tosca.Gas
		revision   tosca.Revision
		status     tosca.AccessStatus
		wantedCost tosca.Gas
	}{
		"warm account": {account, berlin, warm, 100},
		"cold account": {account, berlin, cold, 2600},
		"warm storage": {storage, berlin, warm, 100},
		"cold storage": {storage, berlin, cold, 2100},

		"warm account since amsterdam": {account, amsterdam, warm, WarmStorageReadCostEIP2929},
		"cold account since amsterdam": {account, amsterdam, cold, ColdAccountAccessCostEIP8038},
		"warm storage since amsterdam": {storage, amsterdam, warm, WarmStorageReadCostEIP2929},
		"cold storage since amsterdam": {storage, amsterdam, cold, ColdStorageAccessCostEIP8038},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if want, got := test.wantedCost, test.cost(test.revision, test.status); want != got {
				t.Errorf("unexpected gas cost, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestCall_ChargesNothingForColdAccessBeforeBerlin(t *testing.T) {
	zero := *uint256.NewInt(0)
	one := *uint256.NewInt(1)
	ctrl := gomock.NewController(t)
	runContext := tosca.NewMockRunContext(ctrl)
	runContext.EXPECT().Call(tosca.Call, gomock.Any()).Return(tosca.CallResult{}, nil)
	ctxt := context{
		params: tosca.Parameters{
			BlockParameters: tosca.BlockParameters{
				Revision: tosca.R07_Istanbul,
			},
		},
		stack:   NewStack(),
		memory:  NewMemory(),
		context: runContext,
		gas:     0,
	}

	ctxt.stack = fillStack(zero, one, zero, zero, zero, zero, zero, zero)

	err := genericCall(&ctxt, tosca.Call)
	if err != nil {
		t.Errorf("genericCall failed: %v", err)
	}
	if ctxt.gas != 0 {
		t.Errorf("unexpected gas cost, wanted 0, got %v", ctxt.gas)
	}
}

func TestCall_ChargesForAccessAfterBerlin(t *testing.T) {
	one := *uint256.NewInt(1)
	zero := *uint256.NewInt(0)
	for _, accessStatus := range []tosca.AccessStatus{tosca.WarmAccess, tosca.ColdAccess} {

		ctrl := gomock.NewController(t)
		runContext := tosca.NewMockRunContext(ctrl)
		runContext.EXPECT().AccessAccount(one.Bytes20()).Return(accessStatus)
		runContext.EXPECT().Call(tosca.Call, gomock.Any()).Return(tosca.CallResult{}, nil)
		delta := tosca.Gas(1)
		ctxt := context{
			params: tosca.Parameters{
				BlockParameters: tosca.BlockParameters{
					Revision: tosca.R09_Berlin,
				},
			},
			stack:   NewStack(),
			memory:  NewMemory(),
			context: runContext,
			gas:     2600 + delta,
		}
		ctxt.stack = fillStack(zero, one, zero, zero, zero, zero, zero, zero)

		err := genericCall(&ctxt, tosca.Call)
		if err != nil {
			t.Errorf("genericCall failed: %v", err)
		}

		want := tosca.Gas(delta)
		if accessStatus == tosca.WarmAccess {
			want = 2500 + delta
		}
		if ctxt.gas != want {
			t.Errorf("unexpected gas cost, wanted %v, got %v", want, ctxt.gas)
		}
	}
}

func TestSelfDestruct_Refund(t *testing.T) {
	tests := map[string]struct {
		destructed bool
		revision   tosca.Revision
		refund     tosca.Gas
	}{
		"istanbul-first-destructed": {
			destructed: true,
			revision:   tosca.R07_Istanbul,
			refund:     24_000,
		},
		"istanbul-not-first-destructed": {
			revision: tosca.R07_Istanbul,
		},
		"berlin-first-destructed": {
			destructed: true,
			revision:   tosca.R09_Berlin,
			refund:     24_000,
		},
		"berlin-not-first-destructed": {
			revision: tosca.R09_Berlin,
		},
		"london-first-destructed": {
			destructed: true,
			revision:   tosca.R10_London,
		},
		"cancun-first-destructed": {
			destructed: true,
			revision:   tosca.R13_Cancun,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			refund := selfDestructRefund(test.destructed, test.revision)
			if refund != test.refund {
				t.Errorf("unexpected refund, wanted %d, got %d", test.refund, refund)
			}
		})
	}
}

func TestSelfDestruct_NewAccountCost(t *testing.T) {

	tests := map[string]struct {
		revision         tosca.Revision
		beneficiaryEmpty bool
		balance          tosca.Value
		cost             tosca.Gas
		stateCost        tosca.Gas
	}{
		"beneficiary empty no balance": {
			revision:         tosca.R15_Osaka,
			beneficiaryEmpty: true,
			balance:          tosca.Value{},
			cost:             0,
		},
		"beneficiary empty with balance": {
			revision:         tosca.R15_Osaka,
			beneficiaryEmpty: true,
			balance:          tosca.Value{1},
			cost:             25_000,
		},
		"beneficiary not empty without balance": {
			revision:         tosca.R15_Osaka,
			beneficiaryEmpty: false,
			balance:          tosca.Value{},
			cost:             0,
		},
		"beneficiary not empty with balance": {
			revision:         tosca.R15_Osaka,
			beneficiaryEmpty: false,
			balance:          tosca.Value{1},
			cost:             0,
		},

		"beneficiary empty with balance since amsterdam": {
			revision:         tosca.R16_Amsterdam,
			beneficiaryEmpty: true,
			balance:          tosca.Value{1},
			cost:             AccountWriteCostEIP8038,
			stateCost:        AccountCreationStateCostAmsterdam,
		},
		"beneficiary not empty with balance since amsterdam": {
			revision:         tosca.R16_Amsterdam,
			beneficiaryEmpty: false,
			balance:          tosca.Value{1},
			cost:             0,
			stateCost:        0,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cost, stateCost := selfDestructNewAccountCost(
				test.revision, test.beneficiaryEmpty, test.balance,
			)
			if cost != test.cost {
				t.Errorf("unexpected gas, wanted %d, got %d", test.cost, cost)
			}
			if stateCost != test.stateCost {
				t.Errorf("unexpected state gas, wanted %d, got %d", test.stateCost, stateCost)
			}
		})
	}
}

func TestSelfDestruct_ExistingAccountToNewBeneficiary(t *testing.T) {
	// This tests produces the combination of context calls/results for the maximum dynamic gas cost possible.
	tests := map[string]struct {
		revision tosca.Revision
		cost     tosca.Gas
	}{
		// 25_000 for new account, 2_600 for beneficiary access
		"cancun": {tosca.R13_Cancun, 25_000 + 2_600},
		// Without a reservoir, the state gas is borrowed from regular gas.
		"amsterdam": {
			tosca.R16_Amsterdam,
			AccountWriteCostEIP8038 + ColdAccountAccessCostEIP8038 +
				AccountCreationStateCostAmsterdam,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			beneficiaryAddress := tosca.Address{1}
			selfAddress := tosca.Address{2}
			// added to gas to ensure operation is not simply setting gas to zero.
			gasDelta := tosca.Gas(1)

			ctrl := gomock.NewController(t)
			runContext := tosca.NewMockRunContext(ctrl)
			runContext.EXPECT().AccessAccount(beneficiaryAddress).Return(tosca.ColdAccess)
			runContext.EXPECT().GetBalance(beneficiaryAddress)
			runContext.EXPECT().GetNonce(beneficiaryAddress)
			runContext.EXPECT().GetCodeSize(beneficiaryAddress)
			runContext.EXPECT().GetBalance(selfAddress).Return(tosca.Value{1})
			runContext.EXPECT().SelfDestruct(selfAddress, beneficiaryAddress).Return(true)
			if test.revision >= tosca.R16_Amsterdam {
				// EIP-7708 logs the moved balance.
				runContext.EXPECT().EmitLog(gomock.Any())
			}

			ctxt := context{
				params: tosca.Parameters{
					BlockParameters: tosca.BlockParameters{
						Revision: test.revision,
					},
					Recipient: selfAddress,
				},
				stack:   NewStack(),
				memory:  NewMemory(),
				context: runContext,
				gas:     test.cost + gasDelta,
			}
			ctxt.stack.push(new(uint256.Int).SetBytes(beneficiaryAddress[:]))

			status, err := opSelfdestruct(&ctxt)
			if err != nil {
				t.Fatalf("unexpected error, got %v", err)
			}
			if want, got := statusSelfDestructed, status; want != got {
				t.Fatalf("unexpected status, wanted %v, got %v", want, got)
			}
			if ctxt.gas != gasDelta {
				t.Errorf("unexpected remaining gas, wanted %v, got %d", gasDelta, ctxt.gas)
			}
		})
	}
}

func TestSelfDestruct_ProperlyReportsNotEnoughGas(t *testing.T) {
	for _, beneficiaryAccess := range []tosca.AccessStatus{tosca.WarmAccess, tosca.ColdAccess} {
		for _, accountEmpty := range []bool{true, false} {
			t.Run(fmt.Sprintf("beneficiaryAccess:%v_accountEmpty:%v", beneficiaryAccess, accountEmpty), func(t *testing.T) {
				beneficiaryAddress := tosca.Address{1}
				selfAddress := tosca.Address{2}

				ctrl := gomock.NewController(t)
				runContext := tosca.NewMockRunContext(ctrl)
				runContext.EXPECT().AccessAccount(beneficiaryAddress).Return(beneficiaryAccess)

				// An unpaid access ends the instruction before any account is read.
				if accountEmpty {
					runContext.EXPECT().GetCodeSize(beneficiaryAddress).Return(1).MaxTimes(1)
				} else {
					runContext.EXPECT().GetCodeSize(beneficiaryAddress).Return(0).MaxTimes(1)
				}
				runContext.EXPECT().GetBalance(beneficiaryAddress).AnyTimes()
				runContext.EXPECT().GetNonce(beneficiaryAddress).AnyTimes()

				runContext.EXPECT().GetBalance(selfAddress).Return(tosca.Value{1}).MaxTimes(1)

				ctxt := context{
					params: tosca.Parameters{
						BlockParameters: tosca.BlockParameters{
							Revision: tosca.R13_Cancun,
						},
						Recipient: selfAddress,
					},
					stack:   NewStack(),
					memory:  NewMemory(),
					context: runContext,
				}
				if beneficiaryAccess == tosca.ColdAccess {
					ctxt.gas += 2600
				}
				if !accountEmpty {
					ctxt.gas += 25000
				}
				ctxt.gas -= 1

				ctxt.stack.push(new(uint256.Int).SetBytes(beneficiaryAddress[:]))

				_, err := opSelfdestruct(&ctxt)
				if err != errOutOfGas {
					t.Fatalf("expected out of gas but got %v", err)
				}

			})
		}
	}
}

func TestSelfDestruct_ReadsNoAccountIfTheBeneficiaryAccessIsUnpaid(t *testing.T) {
	// EIP-7928 leaves an account out of the block access list if its access
	// cannot be paid.
	tests := map[tosca.Revision]tosca.Gas{
		tosca.R13_Cancun:    ColdAccountAccessCostEIP2929,
		tosca.R16_Amsterdam: ColdAccountAccessCostEIP8038,
	}

	for revision, access := range tests {
		t.Run(revision.String(), func(t *testing.T) {
			beneficiary := tosca.Address{1}
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessAccount(beneficiary).Return(tosca.ColdAccess)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = revision
			ctxt.gas = access - 1
			ctxt.stack.push(new(uint256.Int).SetBytes20(beneficiary[:]))

			_, err := opSelfdestruct(&ctxt)

			require.ErrorIs(t, err, errOutOfGas)
		})
	}
}

func TestSelfDestruct_FailsIfTheNewAccountsStateGasIsUnpaid(t *testing.T) {
	beneficiary, self := tosca.Address{1}, tosca.Address{2}
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().AccessAccount(beneficiary).Return(tosca.WarmAccess)
	runContext.EXPECT().GetBalance(self).Return(tosca.Value{1})
	runContext.EXPECT().GetNonce(beneficiary)
	runContext.EXPECT().GetBalance(beneficiary)
	runContext.EXPECT().GetCodeSize(beneficiary)
	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Revision = tosca.R16_Amsterdam
	ctxt.params.Recipient = self
	// Reservoir and regular gas together fall one short of the state charge.
	ctxt.stateGas = AccountCreationStateCostAmsterdam / 2
	ctxt.gas = AccountWriteCostEIP8038 + AccountCreationStateCostAmsterdam/2 - 1
	ctxt.stack.push(new(uint256.Int).SetBytes20(beneficiary[:]))

	_, err := opSelfdestruct(&ctxt)

	require.ErrorIs(t, err, errOutOfGas)
}

func TestSelfDestruct_ReportsTheMovedBalanceInATransferLogSinceAmsterdam(t *testing.T) {
	self := tosca.Address{2}
	beneficiary := tosca.Address{1}
	balance := tosca.Value{31: 5}
	logAddress, err := hex.DecodeString("fffffffffffffffffffffffffffffffffffffffe")
	require.NoError(t, err)
	// keccak256("Transfer(address,address,uint256)")
	transferEvent, err := hex.DecodeString("ddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")
	require.NoError(t, err)

	tests := map[string]struct {
		revision    tosca.Revision
		beneficiary tosca.Address
		balance     tosca.Value
		destructed  bool
		wantLog     bool
	}{
		"transfer to another account":  {tosca.R16_Amsterdam, beneficiary, balance, true, true},
		"transfer without destruction": {tosca.R16_Amsterdam, beneficiary, balance, false, true},
		"transfer of nothing":          {tosca.R16_Amsterdam, beneficiary, tosca.Value{}, true, false},
		"transfer to self":             {tosca.R16_Amsterdam, self, balance, true, false},
		"before amsterdam":             {tosca.R15_Osaka, beneficiary, balance, true, false},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			runContext := tosca.NewMockRunContext(ctrl)
			runContext.EXPECT().AccessAccount(test.beneficiary).Return(tosca.WarmAccess)
			runContext.EXPECT().GetBalance(self).Return(test.balance).AnyTimes()
			if test.beneficiary != self {
				runContext.EXPECT().GetBalance(test.beneficiary).Return(tosca.Value{1}).AnyTimes()
			}
			runContext.EXPECT().GetNonce(gomock.Any()).AnyTimes()
			runContext.EXPECT().GetCodeSize(gomock.Any()).AnyTimes()
			runContext.EXPECT().SelfDestruct(self, test.beneficiary).Return(test.destructed)
			if test.wantLog {
				var from, to tosca.Hash
				copy(from[12:], self[:])
				copy(to[12:], test.beneficiary[:])
				runContext.EXPECT().EmitLog(tosca.Log{
					Address: tosca.Address(logAddress),
					Topics:  []tosca.Hash{tosca.Hash(transferEvent), from, to},
					Data:    test.balance[:],
				})
			}

			ctxt := getEmptyContext()
			ctxt.params.Revision = test.revision
			ctxt.params.Recipient = self
			ctxt.context = runContext
			ctxt.gas = 1 << 20
			ctxt.stack.push(new(uint256.Int).SetBytes(test.beneficiary[:]))

			status, err := opSelfdestruct(&ctxt)
			if err != nil {
				t.Fatalf("execution failed: %v", err)
			}
			if want, got := statusSelfDestructed, status; want != got {
				t.Fatalf("unexpected status, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestComputeCodeSizeCost(t *testing.T) {
	osaka, amsterdam := tosca.R15_Osaka, tosca.R16_Amsterdam
	const amsterdamLimit = 2 * maxCodeSizeEIP7954
	tests := map[string]struct {
		revision tosca.Revision
		size     uint64
		cost     tosca.Gas
		fails    bool
	}{
		"at the limit":                    {osaka, 24576 * 2, 3072, false},
		"beyond the limit":                {osaka, 24576*2 + 1, 0, true},
		"at the limit of amsterdam":       {amsterdam, amsterdamLimit, amsterdamLimit / 32 * 2, false},
		"beyond the limit of amsterdam":   {amsterdam, amsterdamLimit + 1, 0, true},
		"beyond the limit before it grew": {amsterdam, 24576*2 + 1, 3074, false},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cost, err := computeCodeSizeCost(test.revision, test.size)
			if want, got := test.fails, err != nil; want != got {
				t.Fatalf("unexpected error for size %d: %v", test.size, err)
			}
			if cost != test.cost {
				t.Errorf("unexpected cost, wanted %d, got %d", test.cost, cost)
			}
		})
	}
}

func TestGenericCreate_ReportsErrors(t *testing.T) {
	one := uint256.NewInt(1)
	tests := map[string]struct {
		offset, size  uint256.Int
		kind          tosca.CallKind
		revision      tosca.Revision
		expectedError error
	}{
		"not enough gas for code size": {
			offset:        *one,
			size:          *uint256.NewInt(31),
			revision:      tosca.R12_Shanghai,
			kind:          tosca.Create,
			expectedError: errOutOfGas,
		},
		"gas not checked for max code size before shanghai": {
			offset:        *one,
			size:          *uint256.NewInt(31),
			revision:      tosca.R11_Paris,
			kind:          tosca.Create,
			expectedError: nil,
		},
		"not enough gas for create2 init code hashing": {
			offset:        *one,
			size:          *one,
			kind:          tosca.Create2,
			expectedError: errOutOfGas,
		},
		"does not charge init code hashing in create": {
			offset:        *one,
			size:          *one,
			kind:          tosca.Create,
			expectedError: nil,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			mockRunContext := tosca.NewMockRunContext(gomock.NewController(t))
			mockRunContext.EXPECT().Call(gomock.Any(), gomock.Any()).Return(tosca.CallResult{}, nil).AnyTimes()
			ctxt := getEmptyContext()
			ctxt.context = mockRunContext
			ctxt.params.Revision = test.revision
			ctxt.gas = 3

			ctxt.stack.push(uint256.NewInt(0)) // salt
			ctxt.stack.push(&test.size)
			ctxt.stack.push(&test.offset)
			ctxt.stack.push(uint256.NewInt(0)) // value

			err := genericCreate(&ctxt, test.kind)
			if err != test.expectedError {
				t.Errorf("unexpected err. wanted %v, got %v", test.expectedError, err)
			}
		})
	}
}

func TestGenericCreate_ResultIsWrittenToStack(t *testing.T) {
	CreatedAddress := tosca.Address([20]byte{19: 0x1})
	for _, success := range []bool{true, false} {
		runContext := tosca.NewMockRunContext(gomock.NewController(t))
		runContext.EXPECT().Call(gomock.Any(), gomock.Any()).Return(tosca.CallResult{Success: success, CreatedAddress: CreatedAddress}, nil)
		ctxt := getEmptyContext()
		ctxt.context = runContext
		ctxt.stack.push(uint256.NewInt(0))
		ctxt.stack.push(uint256.NewInt(0))
		ctxt.stack.push(uint256.NewInt(0))
		err := genericCreate(&ctxt, tosca.Create)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := uint256.NewInt(0)
		if success {
			want = new(uint256.Int).SetBytes(CreatedAddress[:])
		}
		if got := ctxt.stack.peek(); !want.Eq(got) {
			t.Errorf("unexpected return value, wanted %v, got %v", want, got)
		}
	}
}

func TestGenericCreate_ForwardsParametersAndReturnsCalleeResult(t *testing.T) {
	require := require.New(t)
	recipient := tosca.Address{1}
	initCode := tosca.Data{0xaa, 0xbb}
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().GetBalance(recipient).Return(tosca.Value{31: 5})
	runContext.EXPECT().Call(tosca.Create2, tosca.CallParameters{
		Sender: recipient,
		Value:  tosca.Value{31: 1},
		Input:  initCode,
		Gas:    64_000 - 1_000, // all but one 64th
		Salt:   tosca.Hash{31: 9},
	}).Return(tosca.CallResult{Output: []byte{0x01}, GasLeft: 100, GasRefund: 3}, nil)
	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Recipient = recipient
	require.NoError(ctxt.memory.set(uint256.NewInt(0), initCode, &context{gas: 3}))
	initCodeHashing := tosca.Gas(6)
	ctxt.gas = 64_000 + initCodeHashing
	// top of stack first: value, offset, size, salt
	ctxt.stack = fillStack(*uint256.NewInt(1), *uint256.NewInt(0), *uint256.NewInt(2), *uint256.NewInt(9))

	require.NoError(genericCreate(&ctxt, tosca.Create2))

	require.Equal(uint256.NewInt(0), ctxt.stack.peek())
	require.Equal([]byte{0x01}, ctxt.returnData)
	require.Equal(tosca.Gas(64_000-63_000+100), ctxt.gas)
	require.Equal(tosca.Gas(3), ctxt.refund)
}

func TestNewContractAddress_MatchesGoEthereum(t *testing.T) {
	sender := tosca.Address{0x6a, 0xc7, 0xea, 0x33}
	salt := tosca.Hash{31: 7}
	initCode := []byte{0x60, 0x00, 0x60, 0x00}
	for _, nonce := range []uint64{0, 1, 0x7f, 0x80, 0xff, 0x100, math.MaxUint64 - 1} {
		want := crypto.CreateAddress(common.Address(sender), nonce)
		got := newContractAddress(tosca.Create, sender, nonce, salt, initCode)
		require.Equal(t, tosca.Address(want), got, "nonce %d", nonce)
	}
	initCodeHash := crypto.Keccak256(initCode)
	want := crypto.CreateAddress2(common.Address(sender), common.Hash(salt), initCodeHash)
	got := newContractAddress(tosca.Create2, sender, 5, salt, initCode)
	require.Equal(t, tosca.Address(want), got)
}

func TestGenericCreate_AmsterdamAbortsWithoutChargeAtMaxDepthOrExhaustedNonce(t *testing.T) {
	tests := map[string]struct {
		depth int
		nonce uint64
	}{
		"max depth":       {depth: maxCallDepth},
		"exhausted nonce": {nonce: math.MaxUint64},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			recipient := tosca.Address{1}
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().GetNonce(recipient).Return(test.nonce)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = tosca.R16_Amsterdam
			ctxt.params.Depth = test.depth
			ctxt.params.Recipient = recipient
			ctxt.gas = 1_000_000
			ctxt.returnData = []byte{0x01}
			zero := *uint256.NewInt(0)
			ctxt.stack = fillStack(zero, zero, zero)

			require.NoError(t, genericCreate(&ctxt, tosca.Create))

			require.Equal(t, uint256.NewInt(0), ctxt.stack.peek())
			require.Nil(t, ctxt.returnData)
			require.Equal(t, tosca.Gas(1_000_000), ctxt.gas)
			require.Equal(t, tosca.Gas(0), ctxt.chargedStateGas)
		})
	}
}

func TestGenericCreate_AmsterdamChargesAccountCreationOnlyForAnEmptyDestination(t *testing.T) {
	recipient := tosca.Address{1}
	salt := tosca.Hash{31: 7}
	tests := map[string]struct {
		nonce   uint64
		balance tosca.Value
		code    int
		charged bool
	}{
		"empty":        {charged: true},
		"with nonce":   {nonce: 1},
		"with balance": {balance: tosca.Value{31: 1}},
		"with code":    {code: 1},
	}
	for _, kind := range []tosca.CallKind{tosca.Create, tosca.Create2} {
		destination := newContractAddress(kind, recipient, 0, salt, nil)
		for name, test := range tests {
			t.Run(kind.String()+"/"+name, func(t *testing.T) {
				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				runContext.EXPECT().GetNonce(recipient).Return(uint64(0))
				runContext.EXPECT().GetNonce(destination).Return(test.nonce)
				runContext.EXPECT().GetBalance(destination).Return(test.balance).AnyTimes()
				runContext.EXPECT().GetCodeSize(destination).Return(test.code).AnyTimes()
				runContext.EXPECT().Call(kind, gomock.Any()).
					Return(tosca.CallResult{Success: true}, nil)
				ctxt := getEmptyContext()
				ctxt.context = runContext
				ctxt.params.Revision = tosca.R16_Amsterdam
				ctxt.params.Recipient = recipient
				ctxt.gas = 1_000_000
				ctxt.stateGas = AccountCreationStateCostAmsterdam
				// top of stack first: value, offset, size, and salt for CREATE2
				zero, saltWord := *uint256.NewInt(0), *new(uint256.Int).SetBytes32(salt[:])
				ctxt.stack = fillStack(zero, zero, zero, saltWord)

				require.NoError(t, genericCreate(&ctxt, kind))

				want := tosca.Gas(0)
				if test.charged {
					want = AccountCreationStateCostAmsterdam
				}
				require.Equal(t, want, ctxt.chargedStateGas)
			})
		}
	}
}

func TestGenericCreate_AmsterdamFailsIfTheAccountCreationIsUnpaid(t *testing.T) {
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().GetNonce(gomock.Any()).AnyTimes()
	runContext.EXPECT().GetBalance(gomock.Any()).AnyTimes()
	runContext.EXPECT().GetCodeSize(gomock.Any()).AnyTimes()
	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Revision = tosca.R16_Amsterdam
	// Reservoir and regular gas together fall one short of the charge.
	ctxt.stateGas = AccountCreationStateCostAmsterdam / 2
	ctxt.gas = AccountCreationStateCostAmsterdam - ctxt.stateGas - 1
	zero := *uint256.NewInt(0)
	ctxt.stack = fillStack(zero, zero, zero)

	require.ErrorIs(t, genericCreate(&ctxt, tosca.Create), errOutOfGas)
}

func TestGenericCreate_AmsterdamRefundsTheAccountCreationIfTheCreationFails(t *testing.T) {
	const (
		gas  = tosca.Gas(1_000_000)
		cost = AccountCreationStateCostAmsterdam
	)
	reservoirs := map[string]tosca.Gas{
		"reservoir covers the charge": cost,
		"reservoir covers half":       cost / 2,
		"no reservoir":                0,
	}

	for _, success := range []bool{true, false} {
		for name, reservoir := range reservoirs {
			t.Run(fmt.Sprintf("success=%t/%s", success, name), func(t *testing.T) {
				require := require.New(t)
				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				runContext.EXPECT().GetNonce(gomock.Any()).AnyTimes()
				runContext.EXPECT().GetBalance(gomock.Any()).AnyTimes()
				runContext.EXPECT().GetCodeSize(gomock.Any()).AnyTimes()
				runContext.EXPECT().Call(tosca.Create, gomock.Any()).DoAndReturn(
					func(_ tosca.CallKind, p tosca.CallParameters) (tosca.CallResult, error) {
						return tosca.CallResult{Success: success, GasLeft: p.Gas}, nil
					})
				ctxt := getEmptyContext()
				ctxt.context = runContext
				ctxt.params.Revision = tosca.R16_Amsterdam
				ctxt.gas = gas
				ctxt.stateGas = reservoir
				zero := *uint256.NewInt(0)
				ctxt.stack = fillStack(zero, zero, zero)

				require.NoError(genericCreate(&ctxt, tosca.Create))

				borrowed := cost - reservoir
				if success {
					require.Equal(gas-borrowed, ctxt.gas)
					require.Equal(tosca.Gas(0), ctxt.stateGas)
					require.Equal(cost, ctxt.chargedStateGas)
					require.Equal(borrowed, ctxt.spilledStateGas)
				} else {
					require.Equal(gas, ctxt.gas)
					require.Equal(reservoir, ctxt.stateGas)
					require.Equal(tosca.Gas(0), ctxt.chargedStateGas)
					require.Equal(tosca.Gas(0), ctxt.spilledStateGas)
				}
			})
		}
	}
}

func TestOpEndWithResult_ReturnsExpectedState(t *testing.T) {
	c := getEmptyContext()
	c.stack.push(uint256.NewInt(1))
	c.stack.push(uint256.NewInt(1))
	c.memory.store = []byte{0x1, 0xff, 0x2}

	err := opEndWithResult(&c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(c.returnData, []byte{0xff}) {
		t.Errorf("unexpected return data, wanted %v, got %v", []byte{0x1}, c.returnData)
	}
}

func TestOpEndWithResult_ReportOverflow(t *testing.T) {
	overflow64 := new(uint256.Int).Add(uint256.NewInt(math.MaxUint64), uint256.NewInt(math.MaxUint64))
	c := getEmptyContext()
	c.stack.push(overflow64)
	c.stack.push(overflow64)
	c.memory.store = []byte{0x1, 0xff, 0x2}
	err := opEndWithResult(&c)
	if err != errOverflow {
		t.Fatalf("should have produced overflow error, instead got: %v", err)
	}
}

func TestInstructions_EIP2929_staticGasCostIsZero(t *testing.T) {
	ops := []vm.OpCode{
		vm.BALANCE, vm.EXTCODECOPY, vm.EXTCODEHASH, vm.EXTCODESIZE, vm.CALL, vm.CALLCODE, vm.DELEGATECALL, vm.STATICCALL,
	}
	for _, op := range ops {
		if getBerlinGasPriceInternal(op) != 0 {
			t.Errorf("expected zero gas cost for %v", op)
		}
	}
}

func TestInstructions_EIP2929_dynamicGasCostReportsOutOfGas(t *testing.T) {
	type accessCost struct {
		warm tosca.Gas
		cold tosca.Gas
	}

	accessCostOf := func(op vm.OpCode, revision tosca.Revision) accessCost {
		const warm = WarmStorageReadCostEIP2929
		amsterdam := revision >= tosca.R16_Amsterdam
		readsCode := op == vm.EXTCODESIZE || op == vm.EXTCODECOPY
		switch {
		case op == vm.SLOAD && amsterdam:
			return accessCost{warm: warm, cold: ColdStorageAccessCostEIP8038}
		case op == vm.SLOAD:
			return accessCost{warm: 100, cold: 2100}
		case readsCode && amsterdam:
			// Reading the code costs a warm access on top.
			return accessCost{warm: warm + warm, cold: ColdAccountAccessCostEIP8038 + warm}
		case amsterdam:
			return accessCost{warm: warm, cold: ColdAccountAccessCostEIP8038}
		}
		return accessCost{warm: 100, cold: 2600}
	}

	tests := map[vm.OpCode]func(*context) error{
		vm.BALANCE:      opBalance,
		vm.EXTCODECOPY:  opExtCodeCopy,
		vm.EXTCODEHASH:  opExtcodehash,
		vm.EXTCODESIZE:  opExtcodesize,
		vm.CALL:         opCall,
		vm.CALLCODE:     opCallCode,
		vm.DELEGATECALL: opDelegateCall,
		vm.STATICCALL:   opStaticCall,
		vm.SLOAD:        opSload,
	}

	for op, implementation := range tests {
		for _, revision := range tosca.GetAllKnownRevisions() {
			if revision < tosca.R09_Berlin {
				continue
			}
			for _, access := range []tosca.AccessStatus{tosca.WarmAccess, tosca.ColdAccess} {
				t.Run(fmt.Sprintf("%v/%v/%v", op, revision, access), func(t *testing.T) {
					ctxt := context{
						params: tosca.Parameters{
							BlockParameters: tosca.BlockParameters{
								Revision: revision,
							},
						},
						stack:  NewStack(),
						memory: NewMemory(),
					}

					accessCosts := accessCostOf(op, revision)

					ctxt.gas = accessCosts.warm - 1
					if access == tosca.ColdAccess {
						ctxt.gas = accessCosts.cold - 1
					}
					mockRunContext := tosca.NewMockRunContext(gomock.NewController(t))
					mockRunContext.EXPECT().AccessStorage(gomock.Any(), gomock.Any()).Return(access).AnyTimes()
					mockRunContext.EXPECT().AccessAccount(gomock.Any()).Return(access).AnyTimes()
					ctxt.context = mockRunContext
					ctxt.stack.stackPointer = 7

					err := implementation(&ctxt)
					if err != errOutOfGas {
						t.Errorf("unexpected error: %v", err)
					}
				})
			}
		}
	}
}

func TestInstructions_ExtCodeSizeAndCopy_ChargeACodeReadSinceAmsterdam(t *testing.T) {
	const warm = WarmStorageReadCostEIP2929
	osaka, amsterdam := tosca.R15_Osaka, tosca.R16_Amsterdam
	tests := map[string]struct {
		revision tosca.Revision
		access   tosca.AccessStatus
		cost     tosca.Gas
	}{
		"warm": {osaka, tosca.WarmAccess, 100},
		"cold": {osaka, tosca.ColdAccess, 2600},
		// Reading the code costs a warm access on top.
		"warm since amsterdam": {amsterdam, tosca.WarmAccess, warm + warm},
		"cold since amsterdam": {amsterdam, tosca.ColdAccess, ColdAccountAccessCostEIP8038 + warm},
	}
	ops := map[vm.OpCode]func(*context) error{
		vm.EXTCODESIZE: opExtcodesize,
		vm.EXTCODECOPY: opExtCodeCopy,
	}

	for op, implementation := range ops {
		for name, test := range tests {
			t.Run(fmt.Sprintf("%v/%s", op, name), func(t *testing.T) {
				require := require.New(t)
				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				runContext.EXPECT().AccessAccount(gomock.Any()).Return(test.access)
				runContext.EXPECT().GetCodeSize(gomock.Any()).AnyTimes()
				runContext.EXPECT().GetCode(gomock.Any()).AnyTimes()
				ctxt := getEmptyContext()
				ctxt.context = runContext
				ctxt.params.Revision = test.revision
				ctxt.gas = test.cost
				// Copying no code costs nothing on top.
				zero := *uint256.NewInt(0)
				ctxt.stack = fillStack(zero, zero, zero, zero)

				require.NoError(implementation(&ctxt))
				require.Equal(tosca.Gas(0), ctxt.gas)
			})
		}
	}
}

func TestInstructions_ExtCodeCopy_ReadsNoCodeIfTheCopyIsUnpaid(t *testing.T) {
	// EIP-7928 leaves an account out of the block access list if a charge due
	// before reading it cannot be paid.
	const warm = WarmStorageReadCostEIP2929
	tests := map[tosca.Revision]tosca.Gas{
		tosca.R15_Osaka: warm,
		// Reading the code costs a warm access on top.
		tosca.R16_Amsterdam: warm + warm,
	}

	for revision, access := range tests {
		t.Run(revision.String(), func(t *testing.T) {
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessAccount(gomock.Any()).Return(tosca.WarmAccess)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = revision
			ctxt.gas = access
			// top of stack first: address, memOffset, codeOffset, length
			zero := *uint256.NewInt(0)
			ctxt.stack = fillStack(zero, zero, zero, *uint256.NewInt(32))

			require.ErrorIs(t, opExtCodeCopy(&ctxt), errOutOfGas)
		})
	}
}

func TestInstructions_EIP2929_SSTOREReportsOutOfGas(t *testing.T) {
	// SSTORE needs to be tested on its own because it demands that at least 2300 gas are available.
	// Hence we cannot take the same testing approach as for the other operations in EIP-2929.

	testGasValues := []tosca.Gas{
		2300, //< SSTORE demands at least 2300 gas to be available
		2301, //< not enough to afford StorageAdded, StorageModified, or StorageDeleted.
	}

	// dynamic gas check can only fail for the following storage status values
	failsForDynamicGas := []tosca.StorageStatus{tosca.StorageAdded, tosca.StorageModified, tosca.StorageDeleted}

	for _, availableGas := range testGasValues {
		for _, storageStatus := range failsForDynamicGas {
			for revision := tosca.R09_Berlin; revision <= newestSupportedRevision; revision++ {
				for _, access := range []tosca.AccessStatus{tosca.WarmAccess, tosca.ColdAccess} {
					t.Run(fmt.Sprintf("%v/%v/%v/%v", vm.SSTORE, revision, access, storageStatus), func(t *testing.T) {

						ctxt := context{
							params: tosca.Parameters{
								BlockParameters: tosca.BlockParameters{
									Revision: revision,
								},
							},
							stack: NewStack(),
						}
						ctxt.gas = availableGas
						mockRunContext := tosca.NewMockRunContext(gomock.NewController(t))
						mockRunContext.EXPECT().AccessStorage(gomock.Any(), gomock.Any()).Return(access).AnyTimes()
						mockRunContext.EXPECT().SetStorage(gomock.Any(), gomock.Any(), gomock.Any()).Return(storageStatus).AnyTimes()
						ctxt.context = mockRunContext
						ctxt.stack.push(uint256.NewInt(1))
						ctxt.stack.push(uint256.NewInt(1))

						err := opSstore(&ctxt)
						if err != errOutOfGas {
							t.Errorf("unexpected error: %v", err)
						}
					})
				}
			}
		}
	}
}

func TestInstructions_Sstore_ReportsOutOfGasAtTheBoundaries(t *testing.T) {
	// EIP-2200 demands more than 2300 gas to be left. From London on,
	// StorageAssigned costs 100 and StorageDeleted costs 2900.
	cancun, amsterdam := tosca.R13_Cancun, tosca.R16_Amsterdam
	const coldDeletionAmsterdam = ColdStorageAccessCostEIP8038 + StorageWriteCostEIP8038
	tests := map[string]struct {
		revision tosca.Revision
		access   tosca.AccessStatus
		status   tosca.StorageStatus
		gas      tosca.Gas
		err      error
	}{
		"at the sentry": {
			cancun, tosca.WarmAccess, tosca.StorageAssigned, 2300, errOutOfGas,
		},
		"just above the sentry": {
			cancun, tosca.WarmAccess, tosca.StorageAssigned, 2301, nil,
		},
		"one below the access and dynamic cost": {
			cancun, tosca.ColdAccess, tosca.StorageDeleted, 2100 + 2900 - 1, errOutOfGas,
		},
		"exactly the access and dynamic cost": {
			cancun, tosca.ColdAccess, tosca.StorageDeleted, 2100 + 2900, nil,
		},
		"one below the access and dynamic cost since amsterdam": {
			amsterdam, tosca.ColdAccess, tosca.StorageDeleted, coldDeletionAmsterdam - 1, errOutOfGas,
		},
		"exactly the access and dynamic cost since amsterdam": {
			amsterdam, tosca.ColdAccess, tosca.StorageDeleted, coldDeletionAmsterdam, nil,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessStorage(gomock.Any(), gomock.Any()).Return(test.access).AnyTimes()
			runContext.EXPECT().SetStorage(gomock.Any(), gomock.Any(), gomock.Any()).Return(test.status).AnyTimes()
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = test.revision
			ctxt.gas = test.gas
			ctxt.stack = fillStack(*uint256.NewInt(1), *uint256.NewInt(0))

			require.ErrorIs(t, opSstore(&ctxt), test.err)
		})
	}
}

func TestInstructions_Sstore_ChargesAccessCostAndGrantsRefund(t *testing.T) {
	// StorageDeleted costs 2900 and refunds 4800 from London on.
	cancun, amsterdam := tosca.R13_Cancun, tosca.R16_Amsterdam
	tests := map[string]struct {
		revision tosca.Revision
		access   tosca.AccessStatus
		gas      tosca.Gas
		refund   tosca.Gas
	}{
		"cold slot": {
			revision: cancun,
			access:   tosca.ColdAccess,
			gas:      2100 + 2900,
			refund:   4800,
		},
		"warm slot": {
			revision: cancun,
			access:   tosca.WarmAccess,
			gas:      2900,
			refund:   4800,
		},
		"cold slot since amsterdam": {
			revision: amsterdam,
			access:   tosca.ColdAccess,
			gas:      ColdStorageAccessCostEIP8038 + StorageWriteCostEIP8038,
			refund:   StorageClearRefundEIP8038,
		},
		"warm slot since amsterdam": {
			revision: amsterdam,
			access:   tosca.WarmAccess,
			gas:      WarmStorageReadCostEIP2929 + StorageWriteCostEIP8038,
			refund:   StorageClearRefundEIP8038,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			require := require.New(t)
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessStorage(gomock.Any(), gomock.Any()).Return(test.access)
			runContext.EXPECT().SetStorage(gomock.Any(), gomock.Any(), gomock.Any()).Return(tosca.StorageDeleted)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = test.revision
			ctxt.gas = test.gas
			ctxt.stack = fillStack(*uint256.NewInt(1), *uint256.NewInt(0))

			require.NoError(opSstore(&ctxt))

			require.Equal(tosca.Gas(0), ctxt.gas)
			require.Equal(test.refund, ctxt.refund)
		})
	}
}

func TestInstructions_Tload_WritesTheLoadedValueOnTheStack(t *testing.T) {
	require := require.New(t)
	value := tosca.Word{31: 0x42}
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().GetTransientStorage(gomock.Any(), gomock.Any()).Return(value)
	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Revision = tosca.R13_Cancun
	ctxt.stack = fillStack(*uint256.NewInt(1))

	require.NoError(opTload(&ctxt))

	require.Equal(uint256.NewInt(0x42), ctxt.stack.peek())
}

func TestInstructions_StorageOps_CallStorageContext(t *testing.T) {
	address := tosca.Address{}
	_, _ = rand.Read(address[:])
	key := tosca.Key{}
	_, _ = rand.Read(key[:])
	value := tosca.Word{}
	_, _ = rand.Read(value[:])

	tests := map[vm.OpCode]struct {
		implementation func(*context) error
		stack          []uint256.Int
	}{
		vm.SLOAD: {
			implementation: opSload,
			stack: []uint256.Int{
				*new(uint256.Int).SetBytes(key[:]),
			},
		},
		vm.SSTORE: {
			implementation: opSstore,
			stack: []uint256.Int{
				*new(uint256.Int).SetBytes(key[:]),
				*new(uint256.Int).SetBytes(value[:]),
			},
		},
	}

	for op, test := range tests {
		t.Run(op.String(), func(t *testing.T) {
			forEachRevision(t, op, func(t *testing.T, revision tosca.Revision) {

				ctxt := getEmptyContext()
				ctxt.params.Recipient = address
				ctxt.params.Revision = revision
				ctxt.stack = fillStack(test.stack...)
				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				if revision >= tosca.R09_Berlin {
					runContext.EXPECT().AccessStorage(address, key).Return(tosca.WarmAccess)
				}
				if op == vm.SLOAD {
					runContext.EXPECT().GetStorage(address, key).Return(value)
				}
				if op == vm.SSTORE {
					runContext.EXPECT().SetStorage(address, key, value)
				}
				ctxt.context = runContext

				err := test.implementation(&ctxt)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				if op == vm.SLOAD {
					if got := ctxt.stack.peek(); got.Cmp(new(uint256.Int).SetBytes(value[:])) != 0 {
						t.Errorf("unexpected return value, wanted %v, got %v", value, got)
					}
				}
			})
		})
	}
}

func TestJumps_checkJumpDestOnlyContainsValidDestinations(t *testing.T) {
	codeHash := tosca.Hash{0x42}
	context := getEmptyContext()
	context.code = tosca.Code{
		byte(vm.STOP),
		byte(vm.ADD),
		byte(vm.JUMPDEST),
		byte(vm.PUSH1),
		byte(0),
		byte(vm.JUMPDEST),
	}
	var analysis analysis

	context.analysis = analysis.analyzeJumpDest(context.code, &codeHash)

	for pc := range 5 {
		context.pc = int32(pc)
		err := checkJumpDest(&context)
		if context.code[context.pc+1] == byte(vm.JUMPDEST) && err != nil {
			t.Errorf("unexpected error: %v", err)
		}
		if context.code[context.pc+1] != byte(vm.JUMPDEST) && err != errInvalidJump {
			t.Errorf("expected errInvalidJump, but got: %v", err)
		}
	}
}

func TestInstructions_JumpOps_LandOnTheJumpDestination(t *testing.T) {
	tests := map[string]tosca.Code{
		"jump": {
			byte(vm.PUSH1), 4, byte(vm.JUMP), byte(vm.INVALID),
			byte(vm.JUMPDEST), byte(vm.PUSH1), 7, byte(vm.STOP),
		},
		"jumpi taken": {
			byte(vm.PUSH1), 1, byte(vm.PUSH1), 6, byte(vm.JUMPI), byte(vm.INVALID),
			byte(vm.JUMPDEST), byte(vm.PUSH1), 7, byte(vm.STOP),
		},
	}

	for name, code := range tests {
		t.Run(name, func(t *testing.T) {
			require := require.New(t)
			ctxt := getEmptyContext()
			ctxt.code = code
			ctxt.analysis = findJumpDestinations(code)

			status, err := steps(&ctxt, false)

			require.NoError(err)
			require.Equal(statusStopped, status)
			require.Equal(1, ctxt.stack.len())
			require.Equal(uint256.NewInt(7), ctxt.stack.peek())
		})
	}
}

func TestInstructions_JumpOpsCheckJUMPDEST(t *testing.T) {
	tests := map[vm.OpCode]struct {
		implementation func(*context) error
		stack          []uint64
	}{
		vm.JUMP: {
			implementation: opJump,
			stack:          []uint64{1},
		},
		vm.JUMPI: {
			implementation: opJumpi,
			stack:          []uint64{1, 1},
		},
	}

	// test that all jump instructions are tested
	for _, op := range allOpCodesWhere(isJump) {
		if _, ok := tests[op]; !ok {
			t.Fatalf("missing test for jump instruction %v", op)
		}
	}

	for op, test := range tests {
		t.Run(op.String(), func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.code = tosca.Code{byte(op)}
			for _, v := range test.stack {
				ctxt.stack.push(uint256.NewInt(v))
			}

			err := test.implementation(&ctxt)
			if want, got := errInvalidJump, err; want != got {
				t.Fatalf("unexpected error, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_ConditionalJumpOpsIgnoreDestinationWhenJumpNotTaken(t *testing.T) {
	zero := *uint256.NewInt(0)
	maxUint256 := *uint256.NewInt(0).Sub(uint256.NewInt(0), uint256.NewInt(1))

	tests := map[vm.OpCode]struct {
		implementation func(*context) error
		stack          []uint256.Int
	}{
		vm.JUMPI: {
			implementation: opJumpi,
			// ignores destination, even if it would overflow
			stack: []uint256.Int{maxUint256, zero},
		},
	}

	for op, test := range tests {
		t.Run(op.String(), func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.code = tosca.Code{byte(op)}
			ctxt.stack = fillStack(test.stack...)

			err := test.implementation(&ctxt)
			if want, got := error(nil), err; want != got {
				t.Fatalf("unexpected error, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_JumpOpsReturnErrorWithJumpDestinationOutOfBounds(t *testing.T) {
	tests := map[vm.OpCode]struct {
		implementation func(*context) error
		stack          []uint256.Int
	}{
		vm.JUMP: {
			implementation: opJump,
			stack: []uint256.Int{
				*uint256.NewInt(math.MaxInt32 + 1),
			},
		},
		vm.JUMPI: {
			implementation: opJumpi,
			stack: []uint256.Int{
				*uint256.NewInt(math.MaxInt32 + 1),
				*uint256.NewInt(1),
			},
		},
	}

	for op, test := range tests {
		t.Run(op.String(), func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.code = tosca.Code{byte(op)}
			ctxt.stack = fillStack(test.stack...)

			err := test.implementation(&ctxt)
			if want, got := errInvalidJump, err; want != got {
				t.Fatalf("unexpected error, wanted %v, got %v", want, got)
			}
		})
	}

}

func TestGetData(t *testing.T) {

	tests := map[string]struct {
		data           []byte
		offset         *uint256.Int
		size           uint64
		expectedResult []byte
	}{
		"returns slice in bounds": {
			data:           []byte{0x00, 0x1, 0x2, 0x3, 0xFF},
			offset:         uint256.NewInt(1),
			size:           3,
			expectedResult: []byte{0x1, 0x2, 0x3},
		},
		"returns empty slice when size is 0": {
			data:           []byte{},
			offset:         uint256.NewInt(0),
			size:           0,
			expectedResult: nil,
		},
		"adds zeroes right padding": {
			data:           []byte{0xFF},
			offset:         uint256.NewInt(0),
			size:           2,
			expectedResult: []byte{0xFF, 0x0},
		},
		"reads beyond limit yield zeroes": {
			data:           []byte{0xFF, 0x1},
			offset:         uint256.NewInt(12),
			size:           2,
			expectedResult: []byte{0x0, 0x0},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			res := getData(test.data, test.offset, test.size)
			if want, got := test.expectedResult, res; !bytes.Equal(want, got) {
				t.Errorf("unexpected data, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestGenericCall_ProperlyReportsErrors(t *testing.T) {

	one := uint256.NewInt(1)
	u64overflow := new(uint256.Int).Add(uint256.NewInt(2), uint256.NewInt(math.MaxUint64))
	address := tosca.Address{1}

	tests := map[string]struct {
		// stack order
		retSize, retOffset, inSize, inOffset, value, provided_gas *uint256.Int
		gas                                                       tosca.Gas
		expectedError                                             error
	}{
		"input offset overflow": {
			// size needs to be one, otherwise offset is ignored.
			inSize:        one,
			inOffset:      u64overflow,
			expectedError: errOverflow,
		},
		"return Size overflow": {
			retSize:       u64overflow,
			expectedError: errOverflow,
		},
		"input memory too big": {
			inSize:        uint256.NewInt(maxMemoryExpansionSize + 1),
			expectedError: errMaxMemoryExpansionSize,
		},
		"not enough gas for output memory expansion": {
			retSize:       one,
			gas:           1,
			expectedError: errOutOfGas,
		},
		"not enough gas for access cost": {
			gas:           99,
			expectedError: errOutOfGas,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessAccount(address).Return(tosca.WarmAccess).AnyTimes()
			runContext.EXPECT().GetNonce(address).AnyTimes()
			runContext.EXPECT().GetBalance(address).AnyTimes()
			runContext.EXPECT().GetCodeSize(address).AnyTimes()

			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = tosca.R13_Cancun
			ctxt.gas = test.gas

			getValueOrZeroOf := func(i *uint256.Int) *uint256.Int {
				if i == nil {
					return uint256.NewInt(0)
				}
				return i
			}

			ctxt.stack.push(getValueOrZeroOf(test.retSize))
			ctxt.stack.push(getValueOrZeroOf(test.retOffset))
			ctxt.stack.push(getValueOrZeroOf(test.inSize))
			ctxt.stack.push(getValueOrZeroOf(test.inOffset))
			ctxt.stack.push(getValueOrZeroOf(test.value))
			ctxt.stack.push(uint256.NewInt(0).SetBytes20(address[:]))
			ctxt.stack.push(getValueOrZeroOf(test.provided_gas))

			err := genericCall(&ctxt, tosca.Call)

			if err != test.expectedError {
				t.Errorf("unexpected status after call, wanted %v, got %v", test.expectedError, err)
			}
		})
	}
}

func TestGenericCall_ChargesForTransferringValue(t *testing.T) {
	caller, target := tosca.Address{1}, tosca.Address{2}
	osaka, amsterdam := tosca.R15_Osaka, tosca.R16_Amsterdam
	call, callCode := tosca.Call, tosca.CallCode
	const (
		warm              = WarmStorageReadCostEIP2929
		transferAmsterdam = AccountWriteCostEIP8038 + CallStipend
	)
	tests := map[string]struct {
		revision    tosca.Revision
		kind        tosca.CallKind
		targetNonce uint64
		cost        tosca.Gas
	}{
		"to an existing account": {osaka, call, 1, 100 + 9000},
		"to a new account":       {osaka, call, 0, 100 + 9000 + 25000},
		// CALLCODE runs in the caller's account, so it never creates one.
		"callcode to a new account": {osaka, callCode, 0, 100 + 9000},

		"to an existing account since amsterdam": {amsterdam, call, 1, warm + transferAmsterdam},
		// Without a reservoir, the state gas is borrowed from regular gas.
		"to a new account since amsterdam": {
			amsterdam, call, 0, warm + transferAmsterdam + AccountCreationStateCostAmsterdam,
		},
		"callcode to a new account since amsterdam": {amsterdam, callCode, 0, warm + transferAmsterdam},
	}

	for name, test := range tests {
		for _, gas := range []tosca.Gas{test.cost - 1, test.cost} {
			t.Run(fmt.Sprintf("%s/gas=%d", name, gas), func(t *testing.T) {
				require := require.New(t)
				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				runContext.EXPECT().AccessAccount(target).Return(tosca.WarmAccess)
				runContext.EXPECT().GetCode(target).AnyTimes()
				runContext.EXPECT().GetNonce(target).Return(test.targetNonce).AnyTimes()
				runContext.EXPECT().GetBalance(target).AnyTimes()
				runContext.EXPECT().GetCodeSize(target).AnyTimes()
				runContext.EXPECT().GetBalance(caller).Return(tosca.Value{31: 1}).AnyTimes()
				if gas == test.cost {
					recipient := target
					if test.kind == tosca.CallCode {
						recipient = caller
					}
					runContext.EXPECT().Call(test.kind, tosca.CallParameters{
						Sender:      caller,
						Recipient:   recipient,
						CodeAddress: target,
						Value:       tosca.Value{31: 1},
						Gas:         CallStipend,
					}).Return(tosca.CallResult{Success: true}, nil)
				}
				ctxt := getEmptyContext()
				ctxt.context = runContext
				ctxt.params.Revision = test.revision
				ctxt.params.Recipient = caller
				ctxt.gas = gas
				// top of stack first: gas, address, value, inOffset, inSize, retOffset, retSize
				zero := *uint256.NewInt(0)
				ctxt.stack = fillStack(
					zero, *new(uint256.Int).SetBytes20(target[:]), *uint256.NewInt(1),
					zero, zero, zero, zero,
				)

				err := genericCall(&ctxt, test.kind)

				if gas < test.cost {
					require.ErrorIs(err, errOutOfGas)
				} else {
					require.NoError(err)
					require.Equal(tosca.Gas(0), ctxt.gas)
				}
			})
		}
	}
}

func TestGenericCall_ReadsNoAccountIfTheValueTransferIsUnpaid(t *testing.T) {
	// EIP-7928 leaves an account out of the block access list if a charge due
	// before reading it cannot be paid.
	tests := map[tosca.Revision]tosca.Gas{
		tosca.R15_Osaka:     CallValueTransferGas,
		tosca.R16_Amsterdam: AccountWriteCostEIP8038 + CallStipend,
	}

	for revision, transfer := range tests {
		t.Run(revision.String(), func(t *testing.T) {
			target := tosca.Address{2}
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessAccount(target).Return(tosca.WarmAccess)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = revision
			ctxt.gas = WarmStorageReadCostEIP2929 + transfer - 1
			// top of stack first: gas, address, value, inOffset, inSize, retOffset, retSize
			zero := *uint256.NewInt(0)
			ctxt.stack = fillStack(
				zero, *new(uint256.Int).SetBytes20(target[:]), *uint256.NewInt(1),
				zero, zero, zero, zero,
			)

			require.ErrorIs(t, genericCall(&ctxt, tosca.Call), errOutOfGas)
		})
	}
}

func TestGenericCall_ReadsAPaidForDelegatedTargetSinceAmsterdam(t *testing.T) {
	caller, account, target := tosca.Address{1}, tosca.Address{2}, tosca.Address{3}
	delegation := append(tosca.Code{0xef, 0x01, 0x00}, target[:]...)
	// Both the account and the delegated target are warm.
	const accesses = 2 * WarmStorageReadCostEIP2929
	paid := accesses + AccountWriteCostEIP8038 + CallStipend
	tests := map[string]struct {
		revision tosca.Revision
		gas      tosca.Gas
		err      error
		wantRead bool
	}{
		"access paid":     {tosca.R16_Amsterdam, paid, nil, true},
		"access not paid": {tosca.R16_Amsterdam, paid - 1, errOutOfGas, false},
		"access paid before amsterdam": {
			tosca.R15_Osaka, accesses + CallValueTransferGas, nil, false,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().AccessAccount(account).Return(tosca.WarmAccess)
			runContext.EXPECT().GetCode(account).Return(delegation)
			runContext.EXPECT().AccessAccount(target).Return(tosca.WarmAccess)
			runContext.EXPECT().GetNonce(account).AnyTimes()
			runContext.EXPECT().GetBalance(account).AnyTimes()
			runContext.EXPECT().GetCodeSize(account).Return(len(delegation)).AnyTimes()
			// The caller cannot pay the value, so the call never reaches the host.
			runContext.EXPECT().GetBalance(caller).AnyTimes()
			if test.wantRead {
				runContext.EXPECT().GetCode(target)
			}
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Revision = test.revision
			ctxt.params.Recipient = caller
			ctxt.gas = test.gas
			// top of stack first: gas, address, value, inOffset, inSize, retOffset, retSize
			zero := *uint256.NewInt(0)
			ctxt.stack = fillStack(
				zero, *new(uint256.Int).SetBytes20(account[:]), *uint256.NewInt(1),
				zero, zero, zero, zero,
			)

			require.Equal(t, test.err, genericCall(&ctxt, tosca.Call))
		})
	}
}

func TestGenericCall_AccountCreationIsRefundedIfTheCallFails(t *testing.T) {
	caller, target := tosca.Address{1}, tosca.Address{2}
	const (
		gas  = tosca.Gas(1_000_000)
		cost = AccountCreationStateCostAmsterdam
		// The callee hands back the stipend unused.
		paid = WarmStorageReadCostEIP2929 + AccountWriteCostEIP8038
	)
	outcomes := map[string]struct {
		balance  tosca.Value
		success  bool
		refunded bool
	}{
		"call succeeds":        {balance: tosca.Value{31: 1}, success: true},
		"caller lacks balance": {refunded: true},
		"callee fails":         {balance: tosca.Value{31: 1}, refunded: true},
	}
	reservoirs := map[string]tosca.Gas{
		"reservoir covers the charge": cost,
		"reservoir covers half":       cost / 2,
		"no reservoir":                0,
	}

	for outcomeName, outcome := range outcomes {
		for reservoirName, reservoir := range reservoirs {
			t.Run(outcomeName+"/"+reservoirName, func(t *testing.T) {
				require := require.New(t)
				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				runContext.EXPECT().AccessAccount(target).Return(tosca.WarmAccess)
				runContext.EXPECT().GetCode(target)
				runContext.EXPECT().GetNonce(target).AnyTimes()
				runContext.EXPECT().GetBalance(target).AnyTimes()
				runContext.EXPECT().GetCodeSize(target).AnyTimes()
				runContext.EXPECT().GetBalance(caller).Return(outcome.balance)
				runContext.EXPECT().Call(tosca.Call, gomock.Any()).DoAndReturn(
					func(_ tosca.CallKind, p tosca.CallParameters) (tosca.CallResult, error) {
						return tosca.CallResult{Success: outcome.success, GasLeft: p.Gas}, nil
					}).MaxTimes(1)
				ctxt := getEmptyContext()
				ctxt.context = runContext
				ctxt.params.Revision = tosca.R16_Amsterdam
				ctxt.params.Recipient = caller
				ctxt.gas = gas
				ctxt.stateGas = reservoir
				// top of stack first: gas, address, value, inOffset, inSize, retOffset, retSize
				zero := *uint256.NewInt(0)
				ctxt.stack = fillStack(
					zero, *new(uint256.Int).SetBytes20(target[:]), *uint256.NewInt(1),
					zero, zero, zero, zero,
				)

				require.NoError(genericCall(&ctxt, tosca.Call))

				borrowed := cost - reservoir
				if outcome.refunded {
					require.Equal(gas-paid, ctxt.gas)
					require.Equal(reservoir, ctxt.stateGas)
					require.Equal(tosca.Gas(0), ctxt.chargedStateGas)
					require.Equal(tosca.Gas(0), ctxt.spilledStateGas)
				} else {
					require.Equal(gas-paid-borrowed, ctxt.gas)
					require.Equal(tosca.Gas(0), ctxt.stateGas)
					require.Equal(cost, ctxt.chargedStateGas)
					require.Equal(borrowed, ctxt.spilledStateGas)
				}
			})
		}
	}
}

func TestGenericCall_ForwardsGasWithStipendAndReturnsCalleeResult(t *testing.T) {
	require := require.New(t)
	recipient := tosca.Address{1}
	target := tosca.Address{2}
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().GetNonce(target).Return(uint64(1))
	runContext.EXPECT().GetBalance(recipient).Return(tosca.Value{31: 5})
	runContext.EXPECT().Call(tosca.Call, tosca.CallParameters{
		Sender:      recipient,
		Recipient:   target,
		CodeAddress: target,
		Value:       tosca.Value{31: 1},
		Gas:         1_000 + CallStipend,
	}).Return(tosca.CallResult{Success: true, Output: []byte{0xaa, 0xbb}, GasLeft: 500, GasRefund: 7}, nil)
	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Recipient = recipient
	ctxt.gas = 100_000
	// top of stack first: gas, address, value, inOffset, inSize, retOffset, retSize
	ctxt.stack = fillStack(
		*uint256.NewInt(1_000), *new(uint256.Int).SetBytes20(target[:]), *uint256.NewInt(1),
		*uint256.NewInt(0), *uint256.NewInt(0), *uint256.NewInt(0), *uint256.NewInt(2),
	)

	require.NoError(genericCall(&ctxt, tosca.Call))

	require.Equal(uint256.NewInt(1), ctxt.stack.peek())
	require.Equal([]byte{0xaa, 0xbb}, ctxt.memory.store[:2])
	require.Equal([]byte{0xaa, 0xbb}, ctxt.returnData)
	memoryExpansion, valueTransfer := tosca.Gas(3), CallValueTransferGas
	require.Equal(100_000-memoryExpansion-valueTransfer-1_000+500, ctxt.gas)
	require.Equal(tosca.Gas(7), ctxt.refund)
}

func TestGenericCall_CopiesOutputIntoTheReturnArea(t *testing.T) {
	// Memory is filled with 0xff to show which bytes the output overwrites.
	// The return area is the two bytes at offset 1.
	tests := map[string]struct {
		result tosca.CallResult
		memory []byte
	}{
		"output fills the return area": {
			result: tosca.CallResult{Success: true, Output: []byte{1, 2}},
			memory: []byte{0xff, 1, 2, 0xff},
		},
		"output of a failed call is copied as well": {
			result: tosca.CallResult{Output: []byte{1, 2}},
			memory: []byte{0xff, 1, 2, 0xff},
		},
		"output longer than the return area is truncated": {
			result: tosca.CallResult{Success: true, Output: []byte{1, 2, 3}},
			memory: []byte{0xff, 1, 2, 0xff},
		},
		"output shorter than the return area leaves the rest untouched": {
			result: tosca.CallResult{Success: true, Output: []byte{1}},
			memory: []byte{0xff, 1, 0xff, 0xff},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			require := require.New(t)
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().Call(tosca.StaticCall, gomock.Any()).Return(test.result, nil)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			require.NoError(ctxt.memory.set(uint256.NewInt(0), bytes.Repeat([]byte{0xff}, 4), &context{gas: 3}))
			// top of stack first: gas, address, inOffset, inSize, retOffset, retSize
			ctxt.stack = fillStack(
				*uint256.NewInt(0), *uint256.NewInt(0), *uint256.NewInt(0),
				*uint256.NewInt(0), *uint256.NewInt(1), *uint256.NewInt(2),
			)

			require.NoError(genericCall(&ctxt, tosca.StaticCall))

			require.Equal(test.memory, ctxt.memory.store[:4])
			require.Equal([]byte(test.result.Output), ctxt.returnData)
		})
	}
}

func TestGenericCall_CallKindPropagatesStaticMode(t *testing.T) {
	zero := *uint256.NewInt(0)
	one := *uint256.NewInt(1)
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().Call(tosca.StaticCall, gomock.Any()).Return(tosca.CallResult{}, nil)
	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Static = true
	ctxt.stack = fillStack(zero, one, zero, zero, zero, zero, zero)

	err := genericCall(&ctxt, tosca.Call)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGenericCall_ResultIsWrittenToStack(t *testing.T) {
	zero := *uint256.NewInt(0)
	one := *uint256.NewInt(1)
	for _, success := range []bool{true, false} {
		runContext := tosca.NewMockRunContext(gomock.NewController(t))
		runContext.EXPECT().Call(tosca.Call, gomock.Any()).Return(tosca.CallResult{Success: success}, nil)
		ctxt := getEmptyContext()
		ctxt.context = runContext
		ctxt.stack = fillStack(zero, one, zero, zero, zero, zero, zero)
		_ = genericCall(&ctxt, tosca.Call)
		want := uint256.NewInt(0)
		if success {
			want = uint256.NewInt(1)
		}
		if got := ctxt.stack.data[0]; !want.Eq(&got) {
			t.Errorf("unexpected return value, wanted %v, got %v", want, got)
		}
	}
}

func TestGenericCall_HandlesBigProvidedGasValues(t *testing.T) {
	zero := *uint256.NewInt(0)
	gas := tosca.Gas(50_000) // value big enough to cover all gas costs
	tests := map[string]uint256.Int{
		"maxInt64-1": *uint256.NewInt(math.MaxInt64 - 1),
		"maxInt64":   *uint256.NewInt(math.MaxInt64),
		"maxInt64+1": *uint256.NewInt(math.MaxInt64 + 1),
		"maxUint64":  *uint256.NewInt(math.MaxUint64),
	}

	for name, providedGas := range tests {
		t.Run(name, func(t *testing.T) {
			nestedGas := tosca.Gas(gas - gas/64)
			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			runContext.EXPECT().Call(tosca.Call, tosca.CallParameters{Gas: nestedGas}).Return(tosca.CallResult{}, nil)
			ctxt := context{gas: gas}
			ctxt.context = runContext
			ctxt.stack = fillStack(providedGas, zero, zero, zero, zero, zero, zero)

			err := genericCall(&ctxt, tosca.Call)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestGenericCall_ForwardsCallParamsDependingOnCallKind(t *testing.T) {

	zero := *uint256.NewInt(0)
	sender := tosca.Address{1}
	recipient := tosca.Address{2}
	value := tosca.Value{3}
	targetAddress := tosca.Address{4}
	targetAddressU256 := *new(uint256.Int).SetBytes20(targetAddress[:])

	tests := map[tosca.CallKind]struct {
		sender, recipient tosca.Address
		value             tosca.Value
	}{
		tosca.Call: {
			sender:    recipient,
			recipient: targetAddress,
		},
		tosca.StaticCall: {
			sender:    recipient,
			recipient: targetAddress,
		},
		tosca.DelegateCall: {
			sender:    sender,
			recipient: recipient,
			value:     value,
		},
		tosca.CallCode: {
			sender:    recipient,
			recipient: recipient,
		},
	}

	for kind, test := range tests {
		t.Run(kind.String(), func(t *testing.T) {

			runContext := tosca.NewMockRunContext(gomock.NewController(t))
			wantParams := tosca.CallParameters{
				Sender:      test.sender,
				Recipient:   test.recipient,
				Value:       test.value,
				CodeAddress: targetAddress,
			}
			runContext.EXPECT().Call(kind, wantParams).Return(tosca.CallResult{}, nil)
			ctxt := getEmptyContext()
			ctxt.context = runContext
			ctxt.params.Sender = sender
			ctxt.params.Recipient = recipient
			ctxt.params.Value = value

			ctxt.stack = fillStack(zero, targetAddressU256, zero, zero, zero, zero, zero)

			err := genericCall(&ctxt, kind)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestGenericCall_DelegationDesignationIsBilledOnlyInPrague(t *testing.T) {
	targetAddress := tosca.Address{0x42}
	delegationCode := append(tosca.Code{0xef, 0x01, 0x00}, targetAddress[:]...)
	noDelegationCode := append(tosca.Code{0x00, 0x00, 0x00}, targetAddress[:]...)
	zero := *uint256.NewInt(0)
	tests := map[string]struct {
		revision         tosca.Revision
		toAddressCode    tosca.Code
		access           tosca.AccessStatus
		gasForDelegation tosca.Gas
	}{
		"pre prague, no delegation": {
			revision:         tosca.R13_Cancun,
			toAddressCode:    noDelegationCode,
			gasForDelegation: 0,
		},
		"pre prague, delegation": {
			revision:         tosca.R13_Cancun,
			toAddressCode:    delegationCode,
			gasForDelegation: 0,
		},
		"prague, no delegation": {
			revision:         tosca.R14_Prague,
			toAddressCode:    noDelegationCode,
			gasForDelegation: 0,
		},
		"prague, delegation warm": {
			revision:         tosca.R14_Prague,
			toAddressCode:    delegationCode,
			access:           tosca.WarmAccess,
			gasForDelegation: 100,
		},
		"prague, delegation cold": {
			revision:         tosca.R14_Prague,
			toAddressCode:    delegationCode,
			access:           tosca.ColdAccess,
			gasForDelegation: 2600,
		},
		"amsterdam, delegation warm": {
			revision:         tosca.R16_Amsterdam,
			toAddressCode:    delegationCode,
			access:           tosca.WarmAccess,
			gasForDelegation: WarmStorageReadCostEIP2929,
		},
		"amsterdam, delegation cold": {
			revision:         tosca.R16_Amsterdam,
			toAddressCode:    delegationCode,
			access:           tosca.ColdAccess,
			gasForDelegation: ColdAccountAccessCostEIP8038,
		},
	}

	for _, kind := range []tosca.CallKind{tosca.Call, tosca.StaticCall, tosca.DelegateCall, tosca.CallCode} {
		for name, test := range tests {
			t.Run(kind.String()+"/"+name, func(t *testing.T) {

				runContext := tosca.NewMockRunContext(gomock.NewController(t))
				// EIP-2929 call destination access cost
				runContext.EXPECT().AccessAccount(tosca.Address{}).Return(tosca.WarmAccess)

				runContext.EXPECT().GetCode(tosca.Address{}).Return(test.toAddressCode).MaxTimes(1)
				runContext.EXPECT().AccessAccount(targetAddress).Return(test.access).MaxTimes(1)
				runContext.EXPECT().GetCode(targetAddress).AnyTimes()
				runContext.EXPECT().Call(kind, gomock.Any()).Return(tosca.CallResult{}, nil)

				ctxt := getEmptyContext()
				ctxt.context = runContext
				ctxt.params.Revision = test.revision
				ctxt.stack = fillStack(zero, zero, zero, zero, zero, zero, zero)
				spareGas := tosca.Gas(100)
				toAddressWarmAccessCost := tosca.Gas(100)
				ctxt.gas = spareGas + toAddressWarmAccessCost + test.gasForDelegation

				err := genericCall(&ctxt, kind)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if ctxt.gas != spareGas {
					t.Errorf("Delegation designation gas was not billed correctly: want %d, got %d", spareGas, ctxt.gas)
				}
			})
		}
	}
}

func TestGenericCall_DelegationDesignationInsufficientGas(t *testing.T) {
	zero := *uint256.NewInt(0)
	targetAddress := tosca.Address{0x42}
	delegationCode := append(tosca.Code{0xef, 0x01, 0x00}, targetAddress[:]...)

	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	// EIP-2929 call destination access cost
	runContext.EXPECT().AccessAccount(tosca.Address{}).Return(tosca.WarmAccess)
	runContext.EXPECT().GetCode(gomock.Any()).Return(delegationCode)
	runContext.EXPECT().AccessAccount(targetAddress).Return(tosca.WarmAccess)

	ctxt := getEmptyContext()
	ctxt.context = runContext
	ctxt.params.Revision = tosca.R14_Prague
	ctxt.stack = fillStack(zero, zero, zero, zero, zero, zero, zero)
	toAddressWarmAccessCost := tosca.Gas(100)
	ctxt.gas = toAddressWarmAccessCost + 99

	if err := genericCall(&ctxt, tosca.Call); !errors.Is(err, errOutOfGas) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestInstructions_ComparisonAndShiftOperations(t *testing.T) {

	zero := *uint256.NewInt(0)
	one := *uint256.NewInt(1)
	two := *uint256.NewInt(2)
	signedMinusOne := *uint256.NewInt(0).Sub(&zero, &one)
	signedMinusTwo := *uint256.NewInt(0).Sub(&zero, &two)
	u256 := *uint256.NewInt(256)
	u257 := *uint256.NewInt(257)

	tests := map[string]struct {
		opImplementation func(*context)
		stackInputs      *stack
		expectedOutput   uint256.Int
	}{
		"isZero/true": {
			opImplementation: opIszero,
			stackInputs:      fillStack(zero),
			expectedOutput:   one,
		},
		"isZero/false": {
			opImplementation: opIszero,
			stackInputs:      fillStack(one),
			expectedOutput:   zero,
		},
		"eq/true": {
			opImplementation: opEq,
			stackInputs:      fillStack(one, one),
			expectedOutput:   one,
		},
		"eq/false": {
			opImplementation: opEq,
			stackInputs:      fillStack(one, two),
			expectedOutput:   zero,
		},
		"lt/true": {
			opImplementation: opLt,
			stackInputs:      fillStack(one, two),
			expectedOutput:   one,
		},
		"lt/false": {
			opImplementation: opLt,
			stackInputs:      fillStack(one, one),
			expectedOutput:   zero,
		},
		"gt/true": {
			opImplementation: opGt,
			stackInputs:      fillStack(two, one),
			expectedOutput:   one,
		},
		"gt/false": {
			opImplementation: opGt,
			stackInputs:      fillStack(one, one),
			expectedOutput:   zero,
		},
		"slt/true": {
			opImplementation: opSlt,
			stackInputs:      fillStack(signedMinusOne, one),
			expectedOutput:   one,
		},
		"slt/false": {
			opImplementation: opSlt,
			stackInputs:      fillStack(one, one),
			expectedOutput:   zero,
		},
		"sgt/true": {
			opImplementation: opSgt,
			stackInputs:      fillStack(one, signedMinusOne),
			expectedOutput:   one,
		},
		"sgt/false": {
			opImplementation: opSgt,
			stackInputs:      fillStack(signedMinusOne, one),
			expectedOutput:   zero,
		},
		"shr/under256": {
			opImplementation: opShr,
			stackInputs:      fillStack(one, two),
			expectedOutput:   one,
		},
		"shr/over256": {
			opImplementation: opShr,
			stackInputs:      fillStack(u256, one),
			expectedOutput:   zero,
		},
		"shl/under256": {
			opImplementation: opShl,
			stackInputs:      fillStack(one, one),
			expectedOutput:   two,
		},
		"shl/over256": {
			opImplementation: opShl,
			stackInputs:      fillStack(u256, one),
			expectedOutput:   zero,
		},
		"sar/under256": {
			opImplementation: opSar,
			stackInputs:      fillStack(one, signedMinusTwo),
			expectedOutput:   signedMinusOne,
		},
		"sar/over256/signed": {
			opImplementation: opSar,
			stackInputs:      fillStack(u257, signedMinusOne),
			expectedOutput:   signedMinusOne,
		},
		"sar/over256/unsigned": {
			opImplementation: opSar,
			stackInputs:      fillStack(u257, one),
			expectedOutput:   zero,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := context{
				stack: test.stackInputs,
			}

			test.opImplementation(&ctxt)
			result := ctxt.stack.pop()
			if result.Cmp(&test.expectedOutput) != 0 {
				t.Errorf("unexpected result, wanted %d, got %d", test.expectedOutput, result)
			}
		})
	}
}

func TestInstructions_CLZRangeOfInputs(t *testing.T) {
	stack := NewStack()
	defer ReturnStack(stack)

	ctxt := context{
		stack: stack,
	}
	ctxt.params.Revision = tosca.R15_Osaka

	stack.push(uint256.NewInt(0))
	err := opClz(&ctxt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result := ctxt.stack.pop(); result.Cmp(uint256.NewInt(256)) != 0 {
		t.Errorf("unexpected result for 0, wanted 256, got %d", result)
	}

	for i := range 256 {
		stack.push(uint256.NewInt(1).Lsh(uint256.NewInt(1), uint(i)))
		err = opClz(&ctxt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result := ctxt.stack.pop(); result.Cmp(uint256.NewInt(255-uint64(i))) != 0 {
			t.Errorf("unexpected result for 1<<%d, wanted %d, got %d", i, 255-uint64(i), result)
		}
	}
}

func TestInstructions_CLZReturnsErrorPreOsaka(t *testing.T) {
	for _, revision := range tosca.GetAllKnownRevisions() {
		stack := NewStack()
		defer ReturnStack(stack)

		ctxt := context{
			stack: stack,
		}

		stack.push(uint256.NewInt(0))
		ctxt.params.Revision = revision

		err := opClz(&ctxt)
		if revision < tosca.R15_Osaka {
			if err != errInvalidRevision {
				t.Fatalf("unexpected error, wanted %v, got %v", errInvalidRevision, err)
			}
		} else {
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	}
}

func TestInstructions_OpExtCodeCopy_CallsContextAndCopiesCodeSlice(t *testing.T) {

	code := []byte{0x1, 0x2, 0x3, 0x4}
	address := tosca.Address{}
	_, _ = rand.Read(address[:])
	var offset uint64 = 1
	var size uint64 = 2

	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().GetCode(address).Return(code)

	ctxt := getEmptyContext()
	ctxt.context = runContext

	ctxt.stack = fillStack(
		*new(uint256.Int).SetBytes(address[:]),
		*uint256.NewInt(0),      // memOffset
		*uint256.NewInt(offset), // codeOffset
		*uint256.NewInt(size),   // length
	)

	err := opExtCodeCopy(&ctxt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want, got := code[offset:offset+size], ctxt.memory.store[0:size]; !bytes.Equal(want, got) {
		t.Errorf("unexpected memory, wanted %v, got %v", want, got)
	}
}

func TestInstructions_opExtcodesize_CallsContextAndWritesResultInStack(t *testing.T) {

	address := tosca.Address{}
	_, _ = rand.Read(address[:])
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().GetCodeSize(address).Return(1234)

	ctxt := getEmptyContext()
	ctxt.context = runContext

	ctxt.stack.push(new(uint256.Int).SetBytes(address[:]))

	err := opExtcodesize(&ctxt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want, got := uint256.NewInt(1234), ctxt.stack.pop(); want.Cmp(got) != 0 {
		t.Errorf("unexpected result, wanted %v, got %v", want, got)
	}
}

func TestOpBlockhash(t *testing.T) {

	hash := tosca.Hash{}
	_, _ = rand.Read(hash[:])
	zeroHash := tosca.Hash{}
	u64overflow := new(uint256.Int).Add(uint256.NewInt(2), uint256.NewInt(math.MaxUint64))

	type testInput struct {
		currentBlockNumber   int64
		requestedBlockNumber *uint256.Int
	}

	tests := map[string]struct {
		expectedValue tosca.Hash
		inputs        map[string]testInput
	}{
		"produces zero if requested block number is older than available history": {
			expectedValue: zeroHash,
			inputs: map[string]testInput{
				"default": {
					currentBlockNumber: 1024, requestedBlockNumber: uint256.NewInt(36),
				},
			},
		},
		"produces zero if requested block number is newer than history": {
			expectedValue: zeroHash,
			inputs: map[string]testInput{
				"current is not included in history": {
					currentBlockNumber: 500, requestedBlockNumber: uint256.NewInt(500),
				},
				"and history has less than 256 elements": {
					currentBlockNumber: 35, requestedBlockNumber: uint256.NewInt(36),
				},
				"and request overflows uint64": {
					currentBlockNumber: 5000, requestedBlockNumber: u64overflow,
				},
			},
		},
		"produces existing hash if requested is in history range": {
			expectedValue: hash,
			inputs: map[string]testInput{
				"default": {currentBlockNumber: 5000, requestedBlockNumber: uint256.NewInt(4990)},
				"and history has less than 256 elements": {
					currentBlockNumber: 128, requestedBlockNumber: uint256.NewInt(16),
				},
			},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {

			for name, input := range test.inputs {
				t.Run(name, func(t *testing.T) {

					ctxt := getEmptyContext()
					ctxt.stack = fillStack(*input.requestedBlockNumber)
					ctxt.params.BlockNumber = input.currentBlockNumber

					runContext := tosca.NewMockRunContext(gomock.NewController(t))
					if hash == test.expectedValue {
						runContext.EXPECT().GetBlockHash(gomock.Any()).Return(hash).AnyTimes()
					}
					ctxt.context = runContext

					opBlockhash(&ctxt)

					if want, got := new(uint256.Int).SetBytes(test.expectedValue[:]), ctxt.stack.pop(); want.Cmp(got) != 0 {
						t.Errorf("unexpected result, wanted %v, got %v", want, got)
					}
				})
			}
		})
	}
}
func TestInstructions_ReturnDataCopy_ReturnsErrorOn(t *testing.T) {

	zero := *uint256.NewInt(0)
	one := *uint256.NewInt(1)
	maxUint64 := *uint256.NewInt(math.MaxUint64)
	uint64Overflow := *new(uint256.Int).Add(&maxUint64, uint256.NewInt(1))
	returnDataSize := uint64(10)

	tests := map[string]struct {
		stack []uint256.Int // memoryOffset, dataOffset, length
	}{
		"length overflow": {
			stack: []uint256.Int{zero, one, uint64Overflow},
		},
		"dataOffset overflow": {
			stack: []uint256.Int{zero, uint64Overflow, one},
		},
		"offset + length overflow": {
			stack: []uint256.Int{zero, maxUint64, one},
		},
		"offset + length greater than returnData": {
			stack: []uint256.Int{zero, zero, *uint256.NewInt(returnDataSize + 1)},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.stack = fillStack(test.stack...)
			ctxt.returnData = make([]byte, returnDataSize)

			err := opReturnDataCopy(&ctxt)
			if err != errOverflow {
				t.Fatalf("expected overflow error, got %v", err)
			}
		})
	}
}

func TestInstructions_ReturnDataOperationsReadContextReturnData(t *testing.T) {
	data := tosca.Data{
		0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
		0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F,
		0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17,
		0x18, 0x19, 0x1A, 0x1B, 0x1C, 0x1D, 0x1E, 0x1F,
	}
	zero := []byte{0}

	tests := map[string]struct {
		size         uint64
		dataOffset   uint64
		memoryOffset uint64
		expected     []byte
	}{
		"base case": {
			size:         32,
			dataOffset:   0,
			memoryOffset: 0,
			expected:     data[0:32],
		},
		"zero size": {
			size:         0,
			dataOffset:   0,
			memoryOffset: 0,
			expected:     []byte{},
		},
		"data offSet": {
			size:         16, // smaller size to ensure no return data overflow
			dataOffset:   8,
			memoryOffset: 0,
			expected:     append(data[8:8+16], bytes.Repeat(zero, 32-16)...),
		},
		"memory offset": {
			size:         32,
			dataOffset:   0,
			memoryOffset: 8,
			expected: append(
				append(bytes.Repeat(zero, 8), data...), bytes.Repeat(zero, 24)...),
		},
		"data and memory offset": {
			size:         16,
			dataOffset:   8,
			memoryOffset: 10,
			expected: append(
				append(bytes.Repeat(zero, 10), data[8:24]...), bytes.Repeat(zero, 6)...),
		},
		"big memory offset": {
			size:         1,
			dataOffset:   0,
			memoryOffset: 100,
			expected:     bytes.Repeat(zero, 128),
		},
	}

	for testname, test := range tests {
		t.Run(testname, func(t *testing.T) {
			ctxt := context{
				gas:        100000, // sufficient gas
				stack:      NewStack(),
				memory:     NewMemory(),
				returnData: data,
			}

			// Test returnDataSize
			opReturnDataSize(&ctxt)
			popAndAssertEqual(t, ctxt.stack, len(data))

			// Test returnDataCopy
			ctxt.stack.push(uint256.NewInt(test.size))         // size
			ctxt.stack.push(uint256.NewInt(test.dataOffset))   // data offset
			ctxt.stack.push(uint256.NewInt(test.memoryOffset)) // mem offset

			err := opReturnDataCopy(&ctxt)
			if err != nil {
				t.Fatalf("opReturnDataCopy failed: %v", err)
			}

			if want, got := test.expected, ctxt.memory.store; !bytes.Equal(want, got) {
				t.Fatalf("unexpected memory store after returnDataCopy, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestOpExp_ProducesCorrectResults(t *testing.T) {
	ctxt := context{gas: tosca.Gas(uint256.NewInt(8).ByteLen() * 50)}
	ctxt.stack = NewStack()
	ctxt.stack.push(uint256.NewInt(8)) // exponent
	ctxt.stack.push(uint256.NewInt(2)) // base
	err := opExp(&ctxt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	expected := uint256.NewInt(256)
	if got := ctxt.stack.pop(); got.Cmp(expected) != 0 {
		t.Errorf("unexpected result, wanted %v, got %v", expected, got)
	}
}

func TestOpExp_ReportsOutOfGas(t *testing.T) {
	ctxt := context{gas: 3}
	ctxt.stack = NewStack()
	ctxt.stack.push(uint256.NewInt(256)) // exponent
	ctxt.stack.push(uint256.NewInt(2))   // base
	err := opExp(&ctxt)
	if err != errOutOfGas {
		t.Errorf("expected out of gas error, got %v", err)
	}
}

func TestInstructions_Sha3_ReportsOutOfGas(t *testing.T) {
	tests := map[string]struct {
		size          uint64
		expectedError error
	}{
		"memory expansion": {
			size:          64,
			expectedError: errOutOfGas,
		},
		"dynamic gas price": {
			size:          1,
			expectedError: errOutOfGas,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := context{gas: 3}
			ctxt.memory = NewMemory()
			ctxt.stack = NewStack()
			ctxt.stack.push(uint256.NewInt(test.size))
			ctxt.stack.push(uint256.NewInt(0))
			err := opSha3(&ctxt)
			if err != test.expectedError {
				t.Fatalf("unexpected error, wanted %v, got %v", test.expectedError, err)
			}
		})
	}
}

func TestInstructions_Sha3_WritesCorrectHashInStack(t *testing.T) {

	want := Keccak256([]byte{0})

	for _, withShaCache := range []bool{true, false} {
		t.Run(fmt.Sprintf("withShaCache:%v", withShaCache), func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.withShaCache = withShaCache
			ctxt.stack.push(uint256.NewInt(1))
			ctxt.stack.push(uint256.NewInt(0))

			err := opSha3(&ctxt)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := ctxt.stack.pop()
			if !bytes.Equal(got.Bytes(), want[:]) {
				t.Errorf("unexpected hash wanted %x, got %x", want, got.Bytes())
			}
		})
	}
}

func TestOpExtCodeHash_WritesHashOnStackIfAccountExists(t *testing.T) {

	tests := map[string]struct {
		accountEmpty bool
	}{
		"account empty":     {accountEmpty: true},
		"account not empty": {accountEmpty: false},
	}

	hash := tosca.Hash{0x1, 0x2, 0x3}
	address := tosca.Address{0x1}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.stack = fillStack(*new(uint256.Int).SetBytes20(address[:]))

			runContext := tosca.NewMockRunContext(gomock.NewController(t))

			runContext.EXPECT().GetBalance(address).AnyTimes()
			runContext.EXPECT().GetNonce(address).AnyTimes()
			if test.accountEmpty {
				runContext.EXPECT().GetCodeSize(address).Return(0)
			} else {
				runContext.EXPECT().GetCodeSize(address).Return(1)
			}

			if !test.accountEmpty {
				runContext.EXPECT().GetCodeHash(address).Return(hash)
			}
			ctxt.context = runContext

			err := opExtcodehash(&ctxt)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			want := hash[:]
			if test.accountEmpty {
				want = []byte{}
			}
			if got := ctxt.stack.pop().Bytes(); !bytes.Equal(want, got) {
				t.Errorf("unexpected result, wanted %v, got %v", want, got)
			}
		})
	}
}

func TestInstructions_opLog(t *testing.T) {

	tests := map[string]struct {
		offset, size  *uint256.Int
		expectedError error
		reduceGas     uint64
	}{
		"returns error if memory expansion fails": {
			offset: uint256.NewInt(math.MaxUint64), size: uint256.NewInt(1),
			expectedError: errOverflow,
		},
		"returns error if word gas cost is more than available gas": {
			offset: uint256.NewInt(10), size: uint256.NewInt(128),
			reduceGas:     1,
			expectedError: errOutOfGas,
		},
		"calls emitLog with recipient, defined order of topics and memory copy": {
			offset: uint256.NewInt(1), size: uint256.NewInt(2),
		},
	}
	for name, test := range tests {
		for n := range 5 {
			t.Run(fmt.Sprintf("%v/LOG%d", name, n), func(t *testing.T) {

				ctxt := getEmptyContext()
				for i := n - 1; i >= 0; i-- {
					ctxt.stack.push(uint256.NewInt(uint64(i)))
				}
				ctxt.stack.push(test.size)
				ctxt.stack.push(test.offset)
				ctxt.gas = tosca.Gas(test.size.Uint64()*8 - test.reduceGas)
				ctxt.params.Recipient = tosca.Address{1}
				// ignore the expansion error to focus on log operation
				// this expansion is done to remove expansion costs (if any) and
				// test word count cost only.
				memoryContents := []byte{0, 1, 2, 3}
				_ = ctxt.memory.set(uint256.NewInt(0), memoryContents, &context{gas: math.MaxInt64})

				if test.expectedError == nil {
					runContext := tosca.NewMockRunContext(gomock.NewController(t))
					runContext.EXPECT().EmitLog(gomock.Any()).Do(func(log tosca.Log) {
						if want, got := ctxt.params.Recipient, log.Address; want != got {
							t.Errorf("unexpected log address, wanted %v, got %v", want, got)
						}
						if want, got := n, len(log.Topics); want != got {
							t.Errorf("unexpected number of topics, wanted %v, got %v", want, got)
						}

						for i := range n {
							if want, got := tosca.Hash(uint256.NewInt(uint64(i)).Bytes32()), log.Topics[i]; want != got {
								t.Errorf("unexpected topic #%d, wanted %v, got %v", i, want, got)
							}
						}
						from := test.offset.Uint64()
						to := from + test.size.Uint64()
						if want, got := memoryContents[from:to], log.Data; !slices.Equal(want, got) {
							t.Errorf("unexpected log data, wanted %v,got %v", want, got)
						}
					})
					ctxt.context = runContext
				}

				err := opLog(&ctxt, n)
				if want, got := test.expectedError, err; want != got {
					t.Fatalf("unexpected error, wanted %v, got %v", want, got)
				}
			})
		}
	}
}

func TestInstructions_opLog_EmitsACopyOfTheMemory(t *testing.T) {
	require := require.New(t)
	var emitted tosca.Log
	runContext := tosca.NewMockRunContext(gomock.NewController(t))
	runContext.EXPECT().EmitLog(gomock.Any()).Do(func(log tosca.Log) { emitted = log })
	ctxt := getEmptyContext()
	ctxt.context = runContext
	require.NoError(ctxt.memory.set(uint256.NewInt(0), []byte{1, 2}, &context{gas: 3}))
	// top of stack first: offset, size
	ctxt.stack = fillStack(*uint256.NewInt(0), *uint256.NewInt(2))

	require.NoError(opLog(&ctxt, 0))
	ctxt.memory.store[0] = 0xff

	require.Equal(tosca.Data{1, 2}, emitted.Data)
}

func TestInstructions_MemoryOperationsAltersMemory(t *testing.T) {
	context := &context{
		stack:  NewStack(),
		memory: NewMemory(),
		gas:    1 << 20,
	}

	// save value using MSTORE8 at offset 0
	context.stack.push(uint256.NewInt(0).SetBytes([]byte{0x24})) // value
	context.stack.push(uint256.NewInt(0))                        // offset
	err := opMstore8(context)
	if err != nil {
		t.Fatalf("unexpected return: %v", err)
	}

	// check memory size
	opMsize(context)
	if want, got := uint256.NewInt(32), context.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}

	// load value using MLOAD at offset 0
	context.stack.push(uint256.NewInt(0)) // offset
	err = opMload(context)
	if err != nil {
		t.Fatalf("unexpected return: %v", err)
	}
	want := uint256.NewInt(0).SetBytes(append([]byte{0x24}, bytes.Repeat([]byte{0x00}, 31)...))
	if got := context.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}

	// save value using MSTORE at offset 32
	context.stack.push(uint256.NewInt(0).SetBytes([]byte{0x42})) // value
	context.stack.push(uint256.NewInt(32))                       // offset
	err = opMstore(context)
	if err != nil {
		t.Fatalf("unexpected return: %v", err)
	}

	// check memory size
	opMsize(context)
	if want, got := uint256.NewInt(64), context.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}

	// load value using MLOAD at offset 32
	context.stack.push(uint256.NewInt(32)) // offset
	err = opMload(context)
	if err != nil {
		t.Fatalf("unexpected return: %v", err)
	}
	want = uint256.NewInt(0).SetBytes([]byte{0x42})
	if got := context.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}

	// save another value using MSTORE at offset 21
	context.stack.push(uint256.NewInt(0).SetBytes([]byte{0x66})) // value
	context.stack.push(uint256.NewInt(21))                       // offset
	err = opMstore(context)
	if err != nil {
		t.Fatalf("unexpected return: %v", err)
	}

	// check memory size
	opMsize(context)
	if want, got := uint256.NewInt(64), context.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}

	// load value from different offset using MLOAD at offset 22
	context.stack.push(uint256.NewInt(22)) // offset
	err = opMload(context)
	if err != nil {
		t.Fatalf("unexpected return: %v", err)
	}
	want = uint256.NewInt(0).SetBytes([]byte{0x66, 0x00})
	if got := context.stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value on top of stack, wanted %v, got %v", want, got)
	}
}

func TestInstructions_MCopy_DoesNothingWithSizeZero(t *testing.T) {

	data := [1024]byte{}
	_, _ = rand.Read(data[:])

	ctxt := getEmptyContext()
	ctxt.params.Revision = tosca.R13_Cancun
	ctxt.stack = fillStack(
		*uint256.NewInt(2500), // destOffset
		*uint256.NewInt(137),  // offset
		*uint256.NewInt(0))    // size
	ctxt.gas = 0

	err := ctxt.memory.set(
		uint256.NewInt(0),
		data[:],
		&context{gas: 1 << 32},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	err = opMcopy(&ctxt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want, got := data[:], ctxt.memory.store; !bytes.Equal(want, got) {
		t.Errorf("unexpected memory, wanted %v, got %v", want, got)
	}
}

func TestInstructions_MCopy_ReturnsErrorOnFailure(t *testing.T) {

	tests := map[string]struct {
		destOffset, offset, size uint64
		expectedError            error
		gasRemoved               uint64
	}{
		"returns error when failed read memory expansion": {
			destOffset: 0, offset: math.MaxUint64, size: 1,
			expectedError: errOverflow,
		},
		"returns error when failed write memory expansion": {
			destOffset: math.MaxUint64, offset: 0, size: 1,
			expectedError: errOverflow,
		},
		"returns error if gas is not enough for size": {
			destOffset: 0, offset: 0, size: 128,
			expectedError: errOutOfGas,
			gasRemoved:    1,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctxt := getEmptyContext()
			ctxt.params.Revision = tosca.R13_Cancun
			ctxt.stack = fillStack(
				*uint256.NewInt(test.destOffset),
				*uint256.NewInt(test.offset),
				*uint256.NewInt(test.size),
			)

			// ignore memory setup errors, to focus on the mcopy operation
			// expansion is done to accumulate memory cost and focus on the
			// word count gas cost.
			_ = ctxt.memory.expandMemory(test.destOffset, test.size, &context{gas: 1 << 32})
			_ = ctxt.memory.expandMemory(test.offset, test.size, &context{gas: 1 << 32})
			ctxt.gas = tosca.Gas(3*tosca.SizeInWords(test.size) - test.gasRemoved)

			err := opMcopy(&ctxt)
			if err != test.expectedError {
				t.Fatalf("unexpected error, wanted %v, got %v", test.expectedError, err)
			}
		})
	}
}

func TestInstructions_MCopy_CopiesOverlappingRanges(t *testing.T) {

	ctxt := getEmptyContext()
	ctxt.params.Revision = tosca.R13_Cancun
	ctxt.stack = fillStack(
		*uint256.NewInt(5),
		*uint256.NewInt(1),
		*uint256.NewInt(10))

	err := ctxt.memory.set(
		uint256.NewInt(0),
		[]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
		&context{gas: 1 << 32},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctxt.gas = tosca.Gas(3 * tosca.SizeInWords(10))

	err = opMcopy(&ctxt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := [32]byte{0, 1, 2, 3, 4, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	if want, got := expected[:], ctxt.memory.store; !bytes.Equal(want, got) {
		t.Errorf("unexpected memory, wanted %v, got %v", want, got)
	}
}

func TestInstructions_ReturnDataCopy_ReturnsOutOfGas(t *testing.T) {
	zero := *uint256.NewInt(0)
	ctxt := context{gas: 3, stack: fillStack(zero, zero, *uint256.NewInt(65))}
	err := opReturnDataCopy(&ctxt)
	if err != errOutOfGas {
		t.Fatalf("expected overflow error, got %v", err)
	}
}

func TestInstructions_ParseDelegationDesignation(t *testing.T) {
	exampleAddress := tosca.Address{0x42, 0x42, 0x42, 0x42, 0x42}
	tests := map[string]struct {
		code         tosca.Code
		isDelegation bool
		address      tosca.Address
	}{
		"delegation": {
			code:         append(tosca.Code{0xef, 0x01, 0x00}, exampleAddress[:]...),
			isDelegation: true,
			address:      exampleAddress,
		},
		"no delegation": {
			code:         append(tosca.Code{0xee, 0x01, 0x00}, exampleAddress[:]...),
			isDelegation: false,
			address:      tosca.Address{},
		},
		"short code": {
			code:         append(tosca.Code{0xef, 0x01, 0x00}, exampleAddress[:len(exampleAddress)-1]...),
			isDelegation: false,
			address:      tosca.Address{},
		},
		"long code": {
			code:         append(tosca.Code{0xef, 0x01, 0x00, 0x42}, exampleAddress[:]...),
			isDelegation: false,
			address:      tosca.Address{},
		},
		"empty code": {
			code:         tosca.Code{},
			isDelegation: false,
			address:      tosca.Address{},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			address, isDelegation := parseDelegationDesignation(test.code)
			if want, got := test.isDelegation, isDelegation; want != got {
				t.Errorf("unexpected delegation flag, wanted %v, got %v", want, got)
			}
			if want, got := test.address, address; want != got {
				t.Errorf("unexpected address, wanted %v, got %v", want, got)
			}
		})
	}
}

////////////////////////////////////////////////////////////////////////////////
// Helper functions

// fillStack creates a new stack and pushes the given values onto it.
// function arguments interpret top of the stack as the rightmost argument.
func fillStack(values ...uint256.Int) *stack {
	s := NewStack()
	for i := len(values) - 1; i >= 0; i-- {
		s.push(&values[i])
	}
	return s
}

func allOpCodesWhere(predicate func(op vm.OpCode) bool) []vm.OpCode {
	res := []vm.OpCode{}
	for idx := range numOpCodes {
		op := vm.OpCode(idx)
		if predicate(op) {
			res = append(res, op)
		}
	}
	return res
}

func allOpCodes() []vm.OpCode {
	return allOpCodesWhere(func(op vm.OpCode) bool { return true })
}

func popAndAssertEqual(t *testing.T, stack *stack, value int) {
	if want, got := uint256.NewInt(uint64(value)), stack.pop(); !want.Eq(got) {
		t.Fatalf("unexpected value popped from stack, wanted %v, got %v", want, got)
	}
}
