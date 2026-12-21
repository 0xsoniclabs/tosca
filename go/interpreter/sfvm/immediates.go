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

import "github.com/0xsoniclabs/tosca/go/tosca/vm"

// Immediate operands of DUPN, SWAPN and EXCHANGE, see EIP-8024. No valid
// operand is a JUMPDEST or a PUSH, so jumpdest analysis needs no change. The
// decoders below are meaningless for invalid operands.

func hasImmediateOperand(op vm.OpCode) bool {
	return op == vm.DUPN || op == vm.SWAPN || op == vm.EXCHANGE
}

func isValidImmediateOperand(op vm.OpCode, x byte) bool {
	switch op {
	case vm.DUPN, vm.SWAPN:
		return x <= 90 || 128 <= x
	case vm.EXCHANGE:
		return x <= 81 || 128 <= x
	}
	return false
}

// decodeSingleImmediate returns the addressed stack depth, in [17, 235].
func decodeSingleImmediate(x byte) int {
	return (int(x) + 145) % 256
}

// decodePairImmediate returns the addressed positions, 1 <= n < m, n+m <= 30.
func decodePairImmediate(x byte) (n int, m int) {
	// The XOR maps the valid operands onto 210 cells of a 16x16 grid, whose upper
	// triangle holds the pairs with m <= 16 and lower triangle those with m > 16.
	q, r := int(x^143)/16, int(x^143)%16
	if q < r {
		return q + 1, r + 1
	}
	return r + 1, 29 - q
}

func minStackSizeForImmediate(op vm.OpCode, x byte) int {
	switch op {
	case vm.DUPN:
		return decodeSingleImmediate(x)
	case vm.SWAPN:
		return decodeSingleImmediate(x) + 1
	case vm.EXCHANGE:
		_, m := decodePairImmediate(x)
		return m + 1
	}
	return 0
}
