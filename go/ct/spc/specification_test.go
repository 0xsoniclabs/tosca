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
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rand"

	"github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/ct/gen"
	"github.com/0xsoniclabs/tosca/go/ct/rlz"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
	"github.com/0xsoniclabs/tosca/go/tosca/vm"
)

func TestSpecification_EachRuleProducesAMatchingTestCase(t *testing.T) {
	for _, rule := range Spec.GetRules() {
		t.Run(rule.Name, func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(0)
			hits := 0
			misses := 0
			err := rule.EnumerateTestCases(rnd, func(state *st.State) rlz.ConsumerResult {
				match, err := rule.Condition.Check(state)
				if err != nil {
					t.Errorf("failed to check rule condition for %v: %v", rule.Name, err)
				} else if match {
					hits++
				} else {
					misses++
				}
				if hits > 0 && misses > 0 {
					return rlz.ConsumeAbort
				}
				return rlz.ConsumeContinue
			})

			if err != nil {
				t.Fatalf("failed to enumerate test cases: %v", err)
			}

			if hits == 0 {
				t.Errorf("no matching test case produced for rule %v", rule.Name)
			}
			if misses == 0 {
				t.Errorf("no non-matching test case produced for rule %v", rule.Name)
			}
		})
	}
}

// TestSpecification_SpecifiedRuleProducesMatchingTestCases is used to verify stability of specific rules.
func TestSpecification_SpecifiedRuleProducesMatchingTestCases(t *testing.T) {

	allRules := Spec.GetRules()

	tests := []string{
		"sstore_with_too_little_gas_",
		"pc_on_data_is_ignored",
		"unknown_revision_is_end",
	}

	for _, ruleName := range tests {
		t.Run(ruleName, func(t *testing.T) {

			rnd := rand.New(0)
			filter := regexp.MustCompile(ruleName)
			rules := FilterRules(allRules, filter)
			if len(rules) == 0 {
				t.Fatalf("no rule found for filter %v", filter)
			}

			rule := rules[0]
			gen := gen.NewStateGenerator()
			rule.Condition.Restrict(gen)
			for i := range 10000 {
				state, err := gen.Generate(rnd)
				if err != nil {
					t.Fatalf("failed to generate a random state at iteration %v: %v", i, err)
				}
				pass, err := rule.Condition.Check(state)
				if err != nil {
					t.Fatalf("at iteration %v failed to check rule condition for %v: %v", i, rule.Name, err)
				}
				if !pass {
					t.Fatalf("at iteration %v State %v \nFailed for conditions: %v\n", i, state, rule.Condition)
				}
			}
		})
	}
}

func TestSpecificationMap_NumberOfTests(t *testing.T) {
	rulesMap := Spec.GetRules()
	rules := getAllRules()

	if len(rulesMap) != len(rules) {
		t.Errorf("Different number of rules: %d vs. %d", len(rules), len(rulesMap))
	}
}

func listGetRulesFor(state *st.State) []rlz.Rule {
	rules := getAllRules()
	result := []rlz.Rule{}
	for _, rule := range rules {
		if valid, err := rule.Condition.Check(state); valid && err == nil {
			result = append(result, rule)
		}
	}
	return result
}

func TestSpecificationMap_SameRulesPerOperation(t *testing.T) {
	const N = 1000

	rnd := rand.New(0)
	generator := gen.NewStateGenerator()

	for range N {
		state, err := generator.Generate(rnd)
		if err != nil {
			t.Fatalf("failed building state: %v", err)
		}

		op, _ := state.Code.GetOperation(int(state.Pc))
		allRulesForState := listGetRulesFor(state)
		rulesFromMap := Spec.GetRulesFor(state)

		if len(allRulesForState) != len(rulesFromMap) {
			t.Errorf("different number of rules for %s: %d vs %d", op, len(allRulesForState), len(rulesFromMap))
		}

		for _, rule := range allRulesForState {
			found := false
			for _, ruleFromMap := range rulesFromMap {
				if rule.Name == ruleFromMap.Name {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("rule %v not found in map", rule.Name)
			}
		}
	}
}

func TestSpecification_OperationNotExecutedIfNotRunning(t *testing.T) {
	// list of known no operations
	knownNoOps := []string{"stopped_is_end", "reverted_is_end", "failed_is_end", "unknown_revision_is_end"}
	statusFreeRules := []string{"unknown_revision_is_end", "pc_on_data_is_ignored"}

	rules := getAllRules()
	for _, rule := range rules {
		opString := rule.Condition.String()
		reg := regexp.MustCompile(`status = ([^\s]+)`)
		substring := reg.FindAllStringSubmatch(opString, 1)

		if len(substring) > 0 {
			statusString := strings.TrimPrefix(substring[0][0], "status = ")

			if statusString != "running" && !slices.Contains(knownNoOps, rule.Name) {
				if ruleToOpString(rule) != "noOp" {
					t.Errorf("Rule has code operation constrain but no status")
				}
				t.Errorf("Rule is not an operation but not in list of known no operations")
			}
		} else {
			if !slices.Contains(statusFreeRules, rule.Name) {
				t.Errorf("Status not defined in rule %s", rule.Name)
			}
		}
	}
}

func TestSpecification_AtMostOneCodeAtPC(t *testing.T) {
	rules := getAllRules()

	for _, rule := range rules {
		opString := rule.Condition.String()

		reg := regexp.MustCompile(`code\[PC\] = ([^\s]+)`)
		substring := reg.FindAllStringSubmatch(opString, 1)
		if len(substring) > 1 {
			t.Errorf("It is not possible to have multiple code constrains on the same code location")
		}
	}
}

func TestSpecification_NumberOfTestCasesMatchesRuleInfo(t *testing.T) {
	rules := getAllRules()

	for _, rule := range rules {
		t.Run(rule.Name, func(t *testing.T) {
			t.Parallel()

			info := rule.GetTestCaseEnumerationInfo()

			counter := 0
			rand := rand.New(0)
			err := rule.EnumerateTestCases(rand, func(*st.State) rlz.ConsumerResult {
				counter++
				return rlz.ConsumeContinue
			})
			if err != nil {
				t.Fatalf("failed to enumerate test cases: %v", err)
			}

			if got, limit := counter, info.TotalNumberOfCases(); got > limit {
				t.Errorf("inconsistent number of test cases, got %d, limit %d", got, limit)
			}
		})
	}
}

func TestSpecification_OnlySelectedRulesApplyToPcOnData(t *testing.T) {
	rulesPcOnData := []string{"pc_on_data_is_ignored"}

	for _, revision := range tosca.GetAllKnownRevisions() {
		for instruction := range 256 {
			code := st.NewCode([]byte{byte(vm.PUSH1), byte(instruction)})
			state := st.NewState(code)

			state.Revision = revision
			state.Status = st.Running
			state.Pc = 1 // point to data

			rules := Spec.GetRulesFor(state)
			if len(rules) == 0 {
				t.Fatalf("no rule found for state with PC pointing to data")
			}

			for _, rule := range rules {
				if !slices.Contains(rulesPcOnData, rule.Name) {
					t.Errorf("rule %s does not expect PC to point to data", rule.Name)
				}
			}
		}
	}
}

func BenchmarkSpecification_GetState(b *testing.B) {
	N := 10000
	rnd := rand.New(0)
	generator := gen.NewStateGenerator()

	states := make([]*st.State, 0, N)
	for range N {
		state, err := generator.Generate(rnd)
		if err != nil {
			b.Fatalf("failed building state: %v", err)
		}
		states = append(states, state)
	}

	b.ResetTimer()
	for _, state := range states {
		Spec.GetRulesFor(state)
	}
}

func BenchmarkSpecification_GetAllRules(b *testing.B) {
	for i := 0; i < b.N; i++ {
		Spec.GetRules()
	}
}

func BenchmarkSpecification_RulesConditionCheck(b *testing.B) {
	state, err := gen.NewStateGenerator().Generate(rand.New(0))
	if err != nil {
		b.Fatal(err)
	}

	for i := 0; i < b.N; i++ {
		rules := Spec.GetRules()
		for _, rule := range rules {
			_, err := rule.Condition.Check(state)
			if err != nil {
				b.Fatalf("invalid benchmark, check returned error %v", err)
			}
		}
	}
}

func TestSumWithOverflow(t *testing.T) {
	max := tosca.Gas(math.MaxInt64)
	tests := map[string]struct {
		inputs   []tosca.Gas
		result   tosca.Gas
		overflow bool
	}{
		"nil": {
			inputs: nil,
			result: 0,
		},
		"empty": {
			inputs: []tosca.Gas{},
			result: 0,
		},
		"single": {
			inputs: []tosca.Gas{12},
			result: 12,
		},
		"single_max": {
			inputs: []tosca.Gas{max},
			result: max,
		},
		"pair_without_overflow": {
			inputs: []tosca.Gas{1, 2},
			result: 3,
		},
		"pair_with_overflow": {
			inputs:   []tosca.Gas{max - 1, 2},
			overflow: true,
		},
		"triple_without_overflow": {
			inputs: []tosca.Gas{1, 2, 3},
			result: 6,
		},
		"triple_with_overflow_in_first_pair": {
			inputs:   []tosca.Gas{max - 1, 2, 4},
			overflow: true,
		},
		"triple_with_overflow_with_last_element": {
			inputs:   []tosca.Gas{max - 3, 2, 4},
			overflow: true,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, overflow := sumWithOverflow(test.inputs...)
			if test.overflow {
				if !overflow {
					t.Errorf("expected sum to overflow, but it did not")
				}
			} else if want := test.result; want != got {
				t.Errorf("unexpected result, wanted %d, got %d", want, got)
			}
		})
	}
}

func TestDecodeSingleImmediate_ValidOperandsDecodeToDistinctDepths(t *testing.T) {
	seen := map[int]bool{}
	for i := range 256 {
		if 90 < i && i < 128 {
			continue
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

func TestDecodePairImmediate_ValidOperandsDecodeToDistinctPositionPairs(t *testing.T) {
	type pair struct{ n, m int }
	seen := map[pair]bool{}
	for i := range 256 {
		if 81 < i && i < 128 {
			continue
		}
		n, m := decodePairImmediate(byte(i))
		if n < 1 || m <= n || n+m > 30 {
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

func TestSpecification_OpsWithDynamicCostHandleOverflowSizes(t *testing.T) {

	indexOfMemParam := map[vm.OpCode][]int{
		vm.MCOPY:          {0, 1, 2},
		vm.CODECOPY:       {0, 2},
		vm.CALLDATACOPY:   {0, 2},
		vm.RETURNDATACOPY: {0, 1, 2},
		vm.REVERT:         {0, 1},
		vm.CREATE:         {1, 2},
		vm.CREATE2:        {1, 2},
		vm.EXTCODECOPY:    {1, 3},
		vm.CALLCODE:       {3, 4, 5, 6},
		vm.SHA3:           {0, 1},
		vm.STATICCALL:     {2, 3, 4, 5},
	}

	testValues := []uint64{st.MaxMemoryExpansionSize, st.MaxMemoryExpansionSize + 1, math.MaxUint64}
	allRules := getAllRules()
	rnd := rand.New(0)

	for op := range indexOfMemParam {
		for revision := common.MinRevision; revision <= common.NewestSupportedRevision; revision++ {
			for _, overflowParameterPosition := range indexOfMemParam[op] {
				for _, value := range testValues {
					t.Run(fmt.Sprintf("%v_%v_%v_%v", op, revision, overflowParameterPosition, value), func(t *testing.T) {

						condition := rlz.And(
							rlz.IsRevision(revision),
							rlz.Eq(rlz.Status(), st.Running),
							rlz.Eq(rlz.Op(rlz.Pc()), vm.OpCode(op)),
							rlz.Eq(rlz.Param(overflowParameterPosition), common.NewU256(value)),
						)

						for i := range 7 {
							if i != overflowParameterPosition {
								condition = rlz.And(condition, rlz.Eq(rlz.Param(i), common.NewU256(1)))
							}
						}

						generator := gen.NewStateGenerator()
						condition.Restrict(generator)

						state, err := generator.Generate(rnd)
						if err != nil {
							t.Fatalf("failed to generate a constrained state: %v", err)
						}

						for _, rule := range allRules {
							match, err := rule.Condition.Check(state)
							if err != nil {
								t.Fatalf("failed to check rule condition for %v: %v", rule.Name, err)
							}
							if match {
								result := state.Clone()
								rule.Effect.Apply(result)
								if result.Status != st.Failed {
									t.Fatalf("Rule %s did not fail with overflow parameter", rule.Name)
								}
								result.Release()
							}
						}
					})
				}
			}
		}
	}
}

func TestNewContractAddress(t *testing.T) {
	tests := map[string]struct {
		kind     tosca.CallKind
		sender   string
		salt     common.U256
		initCode string
		want     string
	}{
		"create": {
			kind:   tosca.Create,
			sender: "6ac7ea33f8831ea9dcc53393aaa88b25a785dbf0",
			want:   "cd234a471b72ba2f1ccf0a70fcaba648a5eecd8d",
		},
		// The cases of create2 are examples of EIP-1014.
		"create2 from zero": {
			kind:     tosca.Create2,
			sender:   "0000000000000000000000000000000000000000",
			initCode: "00",
			want:     "4d1a2e2bb4f88f0250f26ffff098b0b30b26bf38",
		},
		"create2 with salt": {
			kind:     tosca.Create2,
			sender:   "00000000000000000000000000000000deadbeef",
			salt:     common.NewU256(0xcafebabe),
			initCode: "deadbeef",
			want:     "60f3f640a8508fc6a86d45df051962668e1e8ac7",
		},
		"create2 without init code": {
			kind:   tosca.Create2,
			sender: "0000000000000000000000000000000000000000",
			want:   "e33c0c7f7df4809055c3eba6c09cfe4baf1bd9e0",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			sender, err := hex.DecodeString(test.sender)
			if err != nil {
				t.Fatalf("invalid sender: %v", err)
			}
			initCode, err := hex.DecodeString(test.initCode)
			if err != nil {
				t.Fatalf("invalid init code: %v", err)
			}
			got := newContractAddress(test.kind, tosca.Address(sender), test.salt, initCode)
			if want, got := test.want, hex.EncodeToString(got[:]); want != got {
				t.Errorf("unexpected address, wanted %s, got %s", want, got)
			}
		})
	}
}

func TestSpecification_NestedCallsForwardTheReservoirAndAbsorbTheCharge(t *testing.T) {
	ops := []vm.OpCode{vm.CALL, vm.CALLCODE, vm.DELEGATECALL, vm.STATICCALL, vm.CREATE, vm.CREATE2}
	allRules := getAllRules()
	rnd := rand.New(0)

	for _, op := range ops {
		for _, stateGas := range []tosca.Gas{-100, 1000} {
			for _, charged := range []tosca.Gas{-300, 300} {
				t.Run(fmt.Sprintf("%v/stateGas=%d/charged=%d", op, stateGas, charged), func(t *testing.T) {
					condition := rlz.And(
						rlz.IsRevision(tosca.R16_Amsterdam),
						rlz.Eq(rlz.Status(), st.Running),
						rlz.Eq(rlz.Op(rlz.Pc()), op),
						rlz.Eq(rlz.ReadOnly(), false),
					)
					for i := range 7 {
						param := common.NewU256(0)
						if i == 0 && op != vm.CREATE && op != vm.CREATE2 {
							param = common.NewU256(10_000) // < the gas forwarded by a call
						}
						condition = rlz.And(condition, rlz.Eq(rlz.Param(i), param))
					}
					generator := gen.NewStateGenerator()
					condition.Restrict(generator)
					state, err := generator.Generate(rnd)
					if err != nil {
						t.Fatalf("failed to generate a constrained state: %v", err)
					}
					defer state.Release()
					state.Gas = 100_000
					state.StateGas = stateGas
					state.StateGasCharged = 500
					state.CallJournal.Future = []st.FutureCall{{
						Success:         true,
						GasCosts:        1000,
						StateGasCharged: charged,
					}}
					if op == vm.CREATE || op == vm.CREATE2 {
						// An existing destination is not charged for its account creation.
						kind := tosca.Create
						if op == vm.CREATE2 {
							kind = tosca.Create2
						}
						destination := newContractAddress(kind, state.CallContext.AccountAddress, common.NewU256(0), nil)
						state.Accounts.SetBalance(destination, common.NewU256(1))
					}

					matched := false
					for _, rule := range allRules {
						match, err := rule.Condition.Check(state)
						if err != nil {
							t.Fatalf("failed to check rule condition for %v: %v", rule.Name, err)
						}
						if !match {
							continue
						}
						matched = true
						result := state.Clone()
						defer result.Release()
						rule.Effect.Apply(result)

						if len(result.CallJournal.Past) != 1 {
							t.Fatalf("rule %v made no call", rule.Name)
						}
						if want, got := max(0, stateGas), result.CallJournal.Past[0].StateGas; want != got {
							t.Errorf("rule %v forwarded a reservoir of %d, wanted %d", rule.Name, got, want)
						}
						if want, got := stateGas-charged, result.StateGas; want != got {
							t.Errorf("rule %v left state gas %d, wanted %d", rule.Name, got, want)
						}
						if want, got := 500+charged, result.StateGasCharged; want != got {
							t.Errorf("rule %v left state gas charged %d, wanted %d", rule.Name, got, want)
						}
					}
					if !matched {
						t.Fatalf("no rule matches the generated state")
					}
				})
			}
		}
	}
}
