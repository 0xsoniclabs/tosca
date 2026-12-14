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
	"math/big"
	"testing"

	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/ethereum/go-ethereum/common"
	geth "github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/params"
	"go.uber.org/mock/gomock"
)

func TestGethAdapter_StateGasChargeIsSplitOverTheReservoir(t *testing.T) {
	const gas = 1000

	tests := map[string]struct {
		reservoir     uint64
		charged       tosca.Gas
		wantState     uint64
		wantSpilled   uint64
		wantUsedState int64
	}{
		"nothing charged leaves the reservoir alone": {
			reservoir: 500, charged: 0,
			wantState: 500, wantSpilled: 0, wantUsedState: 0,
		},
		"charge covered by the reservoir": {
			reservoir: 500, charged: 200,
			wantState: 300, wantSpilled: 0, wantUsedState: 200,
		},
		"charge exhausting the reservoir": {
			reservoir: 500, charged: 500,
			wantState: 0, wantSpilled: 0, wantUsedState: 500,
		},
		"charge borrowing regular gas": {
			reservoir: 500, charged: 700,
			wantState: 0, wantSpilled: 200, wantUsedState: 700,
		},
		"charge without a reservoir": {
			reservoir: 0, charged: 300,
			wantState: 0, wantSpilled: 300, wantUsedState: 300,
		},
		"net refund refills the reservoir": {
			reservoir: 500, charged: -40,
			wantState: 540, wantSpilled: 0, wantUsedState: -40,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			stateDb := NewMockStateDb(ctrl)
			interpreter := tosca.NewMockInterpreter(ctrl)

			refundShift := uint64(1 << 60)
			stateDb.EXPECT().AddRefund(refundShift)
			stateDb.EXPECT().AddRefund(uint64(0))
			stateDb.EXPECT().GetRefund().Return(refundShift)
			stateDb.EXPECT().SubRefund(refundShift)

			blockParameters := geth.BlockContext{BlockNumber: big.NewInt(24)}
			chainConfig := &params.ChainConfig{ChainID: big.NewInt(42), IstanbulBlock: big.NewInt(23)}
			evm := geth.NewEVM(blockParameters, stateDb, chainConfig, geth.Config{})
			adapter := &gethInterpreterAdapter{evm: evm, interpreter: interpreter}

			interpreter.EXPECT().Run(gomock.Any()).DoAndReturn(
				func(parameters tosca.Parameters) (tosca.Result, error) {
					if got, want := parameters.StateGas, tosca.Gas(test.reservoir); got != want {
						t.Errorf("unexpected reservoir offered, wanted %d, got %d", want, got)
					}
					return tosca.Result{
						Success:         true,
						GasLeft:         parameters.Gas,
						StateGasCharged: test.charged,
					}, nil
				})

			budget := geth.NewGasBudget(gas, test.reservoir)
			contract := geth.NewContract(common.Address{}, common.Address{}, nil, budget, nil)

			if _, err := adapter.Interpret(contract, nil, false); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got, want := contract.Gas.StateGas, test.wantState; got != want {
				t.Errorf("unexpected reservoir left, wanted %d, got %d", want, got)
			}
			if got, want := contract.Gas.Spilled, test.wantSpilled; got != want {
				t.Errorf("unexpected borrowed regular gas, wanted %d, got %d", want, got)
			}
			if got, want := contract.Gas.UsedStateGas, test.wantUsedState; got != want {
				t.Errorf("unexpected state gas used, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestRunContextAdapter_CallCarriesTheStateDimension(t *testing.T) {
	const gas, reservoir = 1000, 500

	charging := geth.GasBudget{ExecutionGas: 400, UsedStateGas: 700, Spilled: 200}
	tests := map[string]struct {
		returned    geth.GasBudget
		err         error
		wantSuccess bool
		wantGasLeft tosca.Gas
		wantCharged tosca.Gas
	}{
		"charge": {
			returned:    charging,
			wantSuccess: true,
			wantGasLeft: 400,
			wantCharged: 700,
		},
		"net refund": {
			returned:    geth.GasBudget{ExecutionGas: gas, StateGas: reservoir + 40, UsedStateGas: -40},
			wantSuccess: true,
			wantGasLeft: gas,
			wantCharged: -40,
		},
		"revert": {
			returned:    charging.ExitRevert(),
			err:         geth.ErrExecutionReverted,
			wantSuccess: false,
			wantGasLeft: 600,
			wantCharged: 0,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			calls := NewMockCallContextInterceptor(ctrl)
			any := gomock.Any()
			calls.EXPECT().Call(any, any, any, any, geth.NewGasBudget(gas, reservoir), any).
				Return(nil, test.returned, test.err)

			evm := newEVMWithPassingChainConfig()
			evm.CallInterceptor = calls
			adapter := &runContextAdapter{evm: evm}

			result, err := adapter.Call(tosca.Call, tosca.CallParameters{Gas: gas, StateGas: reservoir})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got, want := result.Success, test.wantSuccess; got != want {
				t.Errorf("unexpected success, wanted %t, got %t", want, got)
			}
			if got, want := result.GasLeft, test.wantGasLeft; got != want {
				t.Errorf("unexpected gas left, wanted %d, got %d", want, got)
			}
			if got, want := result.StateGasCharged, test.wantCharged; got != want {
				t.Errorf("unexpected state gas charged, wanted %d, got %d", want, got)
			}
		})
	}
}
