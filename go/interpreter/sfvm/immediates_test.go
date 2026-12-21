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
	"testing"

	"github.com/0xsoniclabs/tosca/go/tosca/vm"
)

func TestImmediates_OnlyEip8024InstructionsHaveAnOperand(t *testing.T) {
	withOperand := map[vm.OpCode]bool{vm.DUPN: true, vm.SWAPN: true, vm.EXCHANGE: true}
	for i := 0; i < 256; i++ {
		op := vm.OpCode(i)
		if got, want := hasImmediateOperand(op), withOperand[op]; got != want {
			t.Errorf("hasImmediateOperand(%v) = %t, want %t", op, got, want)
		}
	}
}

func TestImmediates_ExcludedOperandsCannotDisturbJumpdestAnalysis(t *testing.T) {
	for _, op := range []vm.OpCode{vm.DUPN, vm.SWAPN, vm.EXCHANGE} {
		for i := 0; i < 256; i++ {
			operand := vm.OpCode(i)
			if !isValidImmediateOperand(op, byte(i)) {
				continue
			}
			if operand == vm.JUMPDEST || (vm.PUSH0 <= operand && operand <= vm.PUSH32) {
				t.Errorf("%v accepts %v as operand", op, operand)
			}
		}
	}
}

func TestImmediates_SingleOperandsDecodeToDistinctDepths(t *testing.T) {
	seen := map[int]bool{}
	for i := 0; i < 256; i++ {
		if valid := isValidImmediateOperand(vm.DUPN, byte(i)); !valid {
			if 90 < i && i < 128 {
				continue
			}
			t.Fatalf("operand 0x%02x should be valid", i)
		}
		n := decodeSingleImmediate(byte(i))
		if n < 17 || n > 235 {
			t.Errorf("operand 0x%02x decodes to %d, outside [17, 235]", i, n)
		}
		if seen[n] {
			t.Errorf("depth %d is encoded by more than one operand", n)
		}
		seen[n] = true
	}
	if got, want := len(seen), 219; got != want {
		t.Errorf("got %d distinct depths, want %d", got, want)
	}
}

func TestImmediates_SingleOperandsDecodeToTheDepthsOfEip8024(t *testing.T) {
	// The test cases of EIP-8024 and the bounds of both valid ranges.
	tests := map[byte]int{
		0x00: 145,
		0x5a: 235,
		0x80: 17,
		0xdb: 108,
		0xff: 144,
	}
	for operand, want := range tests {
		if got := decodeSingleImmediate(operand); got != want {
			t.Errorf("operand 0x%02x decodes to %d, want %d", operand, got, want)
		}
	}
}

func TestImmediates_PairOperandsDecodeToDistinctPositionPairs(t *testing.T) {
	type pair struct{ n, m int }
	seen := map[pair]bool{}
	for i := 0; i < 256; i++ {
		if valid := isValidImmediateOperand(vm.EXCHANGE, byte(i)); !valid {
			if 81 < i && i < 128 {
				continue
			}
			t.Fatalf("operand 0x%02x should be valid", i)
		}
		n, m := decodePairImmediate(byte(i))
		if n < 1 || n >= m || n+m > 30 {
			t.Errorf("operand 0x%02x decodes to (%d, %d), violating 1 <= n < m and n+m <= 30", i, n, m)
		}
		if seen[pair{n, m}] {
			t.Errorf("pair (%d, %d) is encoded by more than one operand", n, m)
		}
		seen[pair{n, m}] = true
	}
	if got, want := len(seen), 210; got != want {
		t.Errorf("got %d distinct pairs, want %d", got, want)
	}
}

func TestImmediates_PairOperandsDecodeToThePositionPairsOfEip8024(t *testing.T) {
	// The test cases of EIP-8024, the bounds of both valid ranges and the
	// extreme pairs, covering pairs with m <= 16 as well as m > 16.
	type pair struct{ n, m int }
	tests := map[byte]pair{
		0x00: {9, 16},
		0x2f: {1, 19},
		0x50: {14, 16},
		0x51: {14, 15},
		0x80: {1, 16},
		0x8e: {1, 2},
		0x8f: {1, 29},
		0x9d: {2, 3},
		0xff: {1, 22},
	}
	for operand, want := range tests {
		n, m := decodePairImmediate(operand)
		if got := (pair{n, m}); got != want {
			t.Errorf("operand 0x%02x decodes to %v, want %v", operand, got, want)
		}
	}
}

func TestImmediates_MinStackSizeCoversAllAddressedPositions(t *testing.T) {
	for i := 0; i < 256; i++ {
		operand := byte(i)
		if isValidImmediateOperand(vm.DUPN, operand) {
			n := decodeSingleImmediate(operand)
			if got, want := minStackSizeForImmediate(vm.DUPN, operand), n; got != want {
				t.Errorf("DUPN 0x%02x requires %d elements, want %d", i, got, want)
			}
			if got, want := minStackSizeForImmediate(vm.SWAPN, operand), n+1; got != want {
				t.Errorf("SWAPN 0x%02x requires %d elements, want %d", i, got, want)
			}
		}
		if isValidImmediateOperand(vm.EXCHANGE, operand) {
			_, m := decodePairImmediate(operand)
			if got, want := minStackSizeForImmediate(vm.EXCHANGE, operand), m+1; got != want {
				t.Errorf("EXCHANGE 0x%02x requires %d elements, want %d", i, got, want)
			}
		}
	}
	if got := minStackSizeForImmediate(vm.ADD, 0); got != 0 {
		t.Errorf("instruction without operand requires %d elements, want 0", got)
	}
}
