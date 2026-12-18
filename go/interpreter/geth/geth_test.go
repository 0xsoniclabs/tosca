// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package geth

import (
	"math/big"
	"testing"

	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
	"github.com/ethereum/go-ethereum/params"
	"go.uber.org/mock/gomock"
)

func TestGethInterpreter_MakeChainConfigSetsTheCorrectRevision(t *testing.T) {
	revisions := []tosca.Revision{
		tosca.R07_Istanbul,
		tosca.R09_Berlin,
		tosca.R10_London,
		tosca.R11_Paris,
		tosca.R12_Shanghai,
		tosca.R13_Cancun,
		tosca.R14_Prague,
		tosca.R15_Osaka,
		tosca.R16_Amsterdam,
	}

	for _, targetRevision := range revisions {
		t.Run(targetRevision.String(), func(t *testing.T) {
			chainConfig := MakeChainConfig(
				*params.AllEthashProtocolChanges,
				big.NewInt(0),
				targetRevision,
			)

			revisionChecksPreParis := map[tosca.Revision]func(blockNumber *big.Int) bool{
				tosca.R07_Istanbul: chainConfig.IsIstanbul,
				tosca.R09_Berlin:   chainConfig.IsBerlin,
				tosca.R10_London:   chainConfig.IsLondon,
			}
			revisionChecksPostParis := map[tosca.Revision]func(blockNumber *big.Int, blockTime uint64) bool{
				tosca.R12_Shanghai:  chainConfig.IsShanghai,
				tosca.R13_Cancun:    chainConfig.IsCancun,
				tosca.R14_Prague:    chainConfig.IsPrague,
				tosca.R15_Osaka:     chainConfig.IsOsaka,
				tosca.R16_Amsterdam: chainConfig.IsAmsterdam,
			}

			blockNumber := big.NewInt(0)
			blockTime := uint64(0)

			for revision, check := range revisionChecksPreParis {
				if revision <= targetRevision && !check(blockNumber) {
					t.Errorf("%s is before %s and should be supported", revision, targetRevision)
				}
				if revision > targetRevision && check(blockNumber) {
					t.Errorf("%s is after %s and should not be supported", revision, targetRevision)
				}
			}
			for revision, check := range revisionChecksPostParis {
				if revision <= targetRevision && !check(blockNumber, blockTime) {
					t.Errorf("%s is before %s and should be supported", revision, targetRevision)
				}
				if revision > targetRevision && check(blockNumber, blockTime) {
					t.Errorf("%s is after %s and should not be supported", revision, targetRevision)
				}
			}
		})
	}

}

func TestGethInterpreter_NestedValueTransfersEmitTheTransferLogFromAmsterdam(t *testing.T) {
	code := []byte{
		byte(vm.PUSH1), 0, // < return size
		byte(vm.PUSH1), 0, // < return offset
		byte(vm.PUSH1), 0, // < input size
		byte(vm.PUSH1), 0, // < input offset
		byte(vm.PUSH1), 1, // < value
		byte(vm.PUSH1), 0x42, // < recipient
		byte(vm.PUSH2), 0xff, 0xff, // < gas
		byte(vm.CALL),
	}
	sender := tosca.Address{19: 0x01}
	recipient := tosca.Address{19: 0x42}
	value := tosca.NewValue(1)
	transferLog := tosca.Log{
		Address: tosca.Address(params.SystemAddress),
		Topics: []tosca.Hash{
			tosca.Hash(params.EthTransferLogEvent),
			{31: 0x01},
			{31: 0x42},
		},
		Data: value[:],
	}

	for _, revision := range []tosca.Revision{tosca.R15_Osaka, tosca.R16_Amsterdam} {
		t.Run(revision.String(), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			context := tosca.NewMockRunContext(ctrl)
			context.EXPECT().GetBalance(gomock.Any()).Return(value).AnyTimes()
			context.EXPECT().SetBalance(sender, tosca.NewValue(0))
			context.EXPECT().SetBalance(recipient, tosca.NewValue(2))
			context.EXPECT().AccountExists(recipient).Return(true).AnyTimes()
			context.EXPECT().IsAddressInAccessList(gomock.Any()).AnyTimes()
			context.EXPECT().AccessAccount(gomock.Any()).AnyTimes()
			context.EXPECT().GetCode(gomock.Any()).AnyTimes()
			context.EXPECT().CreateSnapshot().AnyTimes()
			if revision >= tosca.R16_Amsterdam {
				context.EXPECT().EmitLog(transferLog)
			}

			result, err := (&gethVm{}).Run(tosca.Parameters{
				Revision:  revision,
				Context:   context,
				Recipient: sender,
				Gas:       100_000,
				Code:      code,
			})
			if err != nil {
				t.Fatalf("failed to run: %v", err)
			}
			if !result.Success {
				t.Fatal("execution was not successful")
			}
		})
	}
}
