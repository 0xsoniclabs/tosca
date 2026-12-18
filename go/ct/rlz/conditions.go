// Copyright (c) 2025 Sonic Operations Ltd
//
// Use of this software is governed by the Business Source License included
// in the LICENSE file and at soniclabs.com/bsl11.
//
// Change Date: 2028-4-16
//
// On the date above, in accordance with the Business Source License, use of
// this software will be governed by the GNU Lesser General Public License v3.

package rlz

import (
	"fmt"
	"math"
	"strings"

	. "github.com/0xsoniclabs/tosca/go/ct/common"
	"github.com/0xsoniclabs/tosca/go/ct/gen"
	"github.com/0xsoniclabs/tosca/go/ct/st"
	"github.com/0xsoniclabs/tosca/go/tosca"
)

// Condition represents a state property.
type Condition interface {
	// Check evaluates the Condition.
	Check(*st.State) (bool, error)

	// Restrict sets constraints on the given StateGenerator such that this
	// Condition holds.
	Restrict(*gen.StateGenerator)

	// GetTestValues produces a list of test values probing the boundary defined
	// by this constraint.
	GetTestValues() []TestValue

	// ToSmt encodes this Condition as an SMT-LIB formula over the state model
	// declared by SmtStateModel.
	ToSmt() string

	fmt.Stringer
}

////////////////////////////////////////////////////////////
// Conjunction

type conjunction struct {
	conditions []Condition
}

func And(conditions ...Condition) Condition {
	if len(conditions) == 1 {
		return conditions[0]
	}
	// Merge nested conjunctions into a single conjunction.
	res := []Condition{}
	for _, cur := range conditions {
		if c, ok := cur.(*conjunction); ok {
			res = append(res, c.conditions...)
		} else {
			res = append(res, cur)
		}
	}
	return &conjunction{conditions: res}
}

func (c *conjunction) Check(s *st.State) (bool, error) {
	for _, cur := range c.conditions {
		r, err := cur.Check(s)
		if !r || err != nil {
			return false, err
		}
	}
	return true, nil
}

func (c *conjunction) Restrict(generator *gen.StateGenerator) {
	for _, cur := range c.conditions {
		cur.Restrict(generator)
	}
}

func (c *conjunction) GetTestValues() []TestValue {
	res := []TestValue{}
	for _, cur := range c.conditions {
		res = append(res, cur.GetTestValues()...)
	}
	return res
}

func (c *conjunction) String() string {
	if len(c.conditions) == 0 {
		return "true"
	}
	first := true
	var builder strings.Builder
	for _, cur := range c.conditions {
		if !first {
			builder.WriteString(" ∧ ")
		} else {
			first = false
		}
		builder.WriteString(cur.String())
	}
	return builder.String()
}

func (c *conjunction) ToSmt() string {
	if len(c.conditions) == 0 {
		return "true"
	}
	terms := make([]string, len(c.conditions))
	for i, cur := range c.conditions {
		terms[i] = cur.ToSmt()
	}
	return fmt.Sprintf("(and %s)", strings.Join(terms, " "))
}

////////////////////////////////////////////////////////////
// Disjunction

type disjunction struct {
	conditions []Condition
}

func Or(conditions ...Condition) Condition {
	if len(conditions) == 0 {
		panic("a disjunction needs at least one condition")
	}
	if len(conditions) == 1 {
		return conditions[0]
	}
	return &disjunction{conditions: conditions}
}

// Check holds if any condition holds. A condition failing to evaluate does not
// hold, like its guarded SMT encoding, so the others still decide.
func (c *disjunction) Check(s *st.State) (bool, error) {
	for _, cur := range c.conditions {
		if r, err := cur.Check(s); err == nil && r {
			return true, nil
		}
	}
	return false, nil
}

func (c *disjunction) Restrict(generator *gen.StateGenerator) {
	c.conditions[0].Restrict(generator)
}

func (c *disjunction) GetTestValues() []TestValue {
	res := []TestValue{}
	for _, cur := range c.conditions {
		res = append(res, cur.GetTestValues()...)
	}
	return res
}

func (c *disjunction) String() string {
	parts := make([]string, len(c.conditions))
	for i, cur := range c.conditions {
		parts[i] = cur.String()
	}
	return "(" + strings.Join(parts, " ∨ ") + ")"
}

func (c *disjunction) ToSmt() string {
	terms := make([]string, len(c.conditions))
	for i, cur := range c.conditions {
		terms[i] = cur.ToSmt()
	}
	return fmt.Sprintf("(or %s)", strings.Join(terms, " "))
}

////////////////////////////////////////////////////////////
// Equal

type eq[T any] struct {
	lhs Expression[T]
	rhs T
}

func Eq[T any](lhs Expression[T], rhs T) Condition {
	return &eq[T]{lhs, rhs}
}

func (e *eq[T]) Check(s *st.State) (bool, error) {
	domain := e.lhs.Domain()
	lhs, err := e.lhs.Eval(s)
	if err != nil {
		return false, err
	}
	return domain.Equal(lhs, e.rhs), nil
}

func (e *eq[T]) Restrict(generator *gen.StateGenerator) {
	e.lhs.Restrict(RestrictEqual, e.rhs, generator)
}

func (e *eq[T]) GetTestValues() []TestValue {
	property := e.lhs.Property()
	domain := e.lhs.Domain()
	restrict := func(generator *gen.StateGenerator, value T) {
		e.lhs.Restrict(RestrictEqual, value, generator)
	}
	res := []TestValue{}
	for _, value := range domain.Samples(e.rhs) {
		res = append(res, NewTestValue(property, domain, value, restrict))
	}
	return res
}

func (e *eq[T]) String() string {
	return fmt.Sprintf("%s = %v", e.lhs, e.rhs)
}

func (e *eq[T]) ToSmt() string { return smtCompare("=", e.lhs.ToSmt(), e.rhs) }

////////////////////////////////////////////////////////////
// Not Equal

type ne[T any] struct {
	lhs Expression[T]
	rhs T
}

func Ne[T any](lhs Expression[T], rhs T) Condition {
	return &ne[T]{lhs, rhs}
}

func (e *ne[T]) Check(s *st.State) (bool, error) {
	domain := e.lhs.Domain()
	lhs, err := e.lhs.Eval(s)
	if err != nil {
		return false, err
	}
	return !domain.Equal(lhs, e.rhs), nil
}

func (e *ne[T]) Restrict(generator *gen.StateGenerator) {
	domain := e.lhs.Domain()
	e.lhs.Restrict(RestrictEqual, domain.SomethingNotEqual(e.rhs), generator)
}

func (e *ne[T]) GetTestValues() []TestValue {
	return Eq(e.lhs, e.rhs).GetTestValues()
}

func (e *ne[T]) String() string {
	return fmt.Sprintf("%s ≠ %v", e.lhs, e.rhs)
}

func (e *ne[T]) ToSmt() string { return smtCompare("distinct", e.lhs.ToSmt(), e.rhs) }

////////////////////////////////////////////////////////////
// Less Than

type lt[T any] struct {
	lhs Expression[T]
	rhs T
}

func Lt[T any](lhs Expression[T], rhs T) Condition {
	return &lt[T]{lhs, rhs}
}

func (c *lt[T]) Check(s *st.State) (bool, error) {
	domain := c.lhs.Domain()
	lhs, err := c.lhs.Eval(s)
	if err != nil {
		return false, err
	}
	return domain.Less(lhs, c.rhs), nil
}

func (c *lt[T]) Restrict(generator *gen.StateGenerator) {
	domain := c.lhs.Domain()
	c.lhs.Restrict(RestrictLess, domain.Predecessor(c.rhs), generator)
}

func (c *lt[T]) GetTestValues() []TestValue {
	return Eq(c.lhs, c.rhs).GetTestValues()
}

func (c *lt[T]) String() string {
	return fmt.Sprintf("%s < %v", c.lhs, c.rhs)
}

func (c *lt[T]) ToSmt() string { return smtCompare("<", c.lhs.ToSmt(), c.rhs) }

////////////////////////////////////////////////////////////
// Less Equal

type le[T any] struct {
	lhs Expression[T]
	rhs T
}

func Le[T any](lhs Expression[T], rhs T) Condition {
	return &le[T]{lhs, rhs}
}

func (c *le[T]) Check(s *st.State) (bool, error) {
	domain := c.lhs.Domain()
	lhs, err := c.lhs.Eval(s)
	if err != nil {
		return false, err
	}
	return domain.Less(lhs, c.rhs) || domain.Equal(lhs, c.rhs), nil
}

func (c *le[T]) Restrict(generator *gen.StateGenerator) {
	c.lhs.Restrict(RestrictLessEqual, c.rhs, generator)
}

func (c *le[T]) GetTestValues() []TestValue {
	return Eq(c.lhs, c.rhs).GetTestValues()
}

func (c *le[T]) String() string {
	return fmt.Sprintf("%s ≤ %v", c.lhs, c.rhs)
}

func (c *le[T]) ToSmt() string { return smtCompare("<=", c.lhs.ToSmt(), c.rhs) }

////////////////////////////////////////////////////////////
// Greater Than

type gt[T any] struct {
	lhs Expression[T]
	rhs T
}

func Gt[T any](lhs Expression[T], rhs T) Condition {
	return &gt[T]{lhs, rhs}
}

func (c *gt[T]) Check(s *st.State) (bool, error) {
	domain := c.lhs.Domain()
	lhs, err := c.lhs.Eval(s)
	if err != nil {
		return false, err
	}
	return !domain.Less(lhs, c.rhs) && !domain.Equal(lhs, c.rhs), nil
}

func (c *gt[T]) Restrict(generator *gen.StateGenerator) {
	domain := c.lhs.Domain()
	c.lhs.Restrict(RestrictGreater, domain.Successor(c.rhs), generator)
}

func (c *gt[T]) GetTestValues() []TestValue {
	return Eq(c.lhs, c.rhs).GetTestValues()
}

func (c *gt[T]) String() string {
	return fmt.Sprintf("%s > %v", c.lhs, c.rhs)
}

func (c *gt[T]) ToSmt() string { return smtCompare(">", c.lhs.ToSmt(), c.rhs) }

////////////////////////////////////////////////////////////
// Greater Equal

type ge[T any] struct {
	lhs Expression[T]
	rhs T
}

func Ge[T any](lhs Expression[T], rhs T) Condition {
	return &ge[T]{lhs, rhs}
}

func (c *ge[T]) Check(s *st.State) (bool, error) {
	domain := c.lhs.Domain()
	lhs, err := c.lhs.Eval(s)
	if err != nil {
		return false, err
	}
	return !domain.Less(lhs, c.rhs), nil
}

func (c *ge[T]) Restrict(generator *gen.StateGenerator) {
	c.lhs.Restrict(RestrictGreaterEqual, c.rhs, generator)
}

func (c *ge[T]) GetTestValues() []TestValue {
	return Eq(c.lhs, c.rhs).GetTestValues()
}

func (c *ge[T]) String() string {
	return fmt.Sprintf("%s ≥ %v", c.lhs, c.rhs)
}

func (c *ge[T]) ToSmt() string { return smtCompare(">=", c.lhs.ToSmt(), c.rhs) }

////////////////////////////////////////////////////////////
// Revision Bounds

type revisionBounds struct{ min, max tosca.Revision }

func RevisionBounds(min, max tosca.Revision) Condition {
	if min > max {
		// This is an specification error, and should not be silently ignored
		panic(fmt.Sprintf("Invalid revision bounds: %v > %v", min, max))
	}
	return &revisionBounds{min, max}
}

func IsRevision(revision tosca.Revision) Condition {
	return RevisionBounds(revision, revision)
}

func IsRevisionCondition(condition Condition) bool {
	_, ok := condition.(*revisionBounds)
	return ok
}

// AnyKnownRevision restricts the revision to any revision covered by the CT specification.
func AnyKnownRevision() Condition {
	return RevisionBounds(MinRevision, NewestSupportedRevision)
}

func (c *revisionBounds) Check(s *st.State) (bool, error) {
	return c.min <= s.Revision && s.Revision <= c.max, nil
}

func (c *revisionBounds) Restrict(generator *gen.StateGenerator) {
	generator.AddRevisionBounds(c.min, c.max)
}

func (c *revisionBounds) GetTestValues() []TestValue {
	property := Property("revision")
	domain := revisionDomain{}
	restrict := func(generator *gen.StateGenerator, revision tosca.Revision) {
		generator.SetRevision(revision)
	}
	res := []TestValue{}
	// If the revision is set to a specific value, only test this value,
	// except if it is the unknown next revision.
	if c.min == c.max && c.min != R99_UnknownNextRevision {
		res = append(res, NewTestValue(property, domain, c.min, restrict))
		return res
	}

	res = append(res, NewTestValue(property, domain, R99_UnknownNextRevision, restrict))
	for r := tosca.Revision(0); r <= NewestSupportedRevision; r++ {
		res = append(res, NewTestValue(property, domain, r, restrict))
	}

	return res
}

func (c *revisionBounds) String() string {
	if c.min == c.max {
		return fmt.Sprintf("revision(%v)", c.min)
	}
	return fmt.Sprintf("revision(%v-%v)", c.min, c.max)
}

func (c *revisionBounds) ToSmt() string {
	return fmt.Sprintf("(and (<= %d revision) (<= revision %d))", c.min, c.max)
}

////////////////////////////////////////////////////////////
// Is Code

type isCode struct {
	position BindableExpression[U256]
}

func IsCode(position BindableExpression[U256]) Condition {
	return &isCode{position}
}

func (c *isCode) Check(s *st.State) (bool, error) {
	pos, err := c.position.Eval(s)
	if err != nil {
		return false, err
	}
	if !pos.IsUint64() || pos.Uint64() > math.MaxInt {
		return true, nil // Out-of-bounds is considered code.
	}
	return s.Code.IsCode(int(pos.Uint64())), nil
}

func (c *isCode) Restrict(generator *gen.StateGenerator) {
	variable := c.position.GetVariable()
	c.position.BindTo(generator)
	generator.AddIsCode(variable)
}

func (c *isCode) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := boolDomain{}
	restrict := func(generator *gen.StateGenerator, isCode bool) {
		variable := c.position.GetVariable()
		c.position.BindTo(generator)
		if isCode {
			generator.AddIsCode(variable)
		} else {
			generator.AddIsData(variable)
		}
	}
	return []TestValue{
		NewTestValue(property, domain, true, restrict),
		NewTestValue(property, domain, false, restrict),
	}
}

func (c *isCode) String() string {
	return fmt.Sprintf("isCode[%s]", c.position)
}

func (c *isCode) ToSmt() string { return smtPredicate("isCode", c.position.ToSmt()) }

////////////////////////////////////////////////////////////
// Is Data

type isData struct {
	position BindableExpression[U256]
}

func IsData(position BindableExpression[U256]) Condition {
	return &isData{position}
}

func (c *isData) Check(s *st.State) (bool, error) {
	pos, err := c.position.Eval(s)
	if err != nil {
		return false, err
	}
	if !pos.IsUint64() || pos.Uint64() > math.MaxInt {
		return false, nil // Out-of-bounds is considered code.
	}
	return s.Code.IsData(int(pos.Uint64())), nil
}

func (c *isData) Restrict(generator *gen.StateGenerator) {
	variable := c.position.GetVariable()
	c.position.BindTo(generator)
	generator.AddIsData(variable)
}

func (c *isData) GetTestValues() []TestValue {
	return IsCode(c.position).GetTestValues()
}

func (c *isData) String() string {
	return fmt.Sprintf("isData[%s]", c.position)
}

func (c *isData) ToSmt() string { return smtNegatedPredicate("isCode", c.position.ToSmt()) }

////////////////////////////////////////////////////////////
// Is Storage Warm

type isStorageWarm struct {
	key BindableExpression[U256]
}

func IsStorageWarm(key BindableExpression[U256]) Condition {
	return &isStorageWarm{key}
}

func (c *isStorageWarm) Check(s *st.State) (bool, error) {
	key, err := c.key.Eval(s)
	if err != nil {
		return false, err
	}
	return s.Storage.IsWarm(key), nil
}

func (c *isStorageWarm) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)
	generator.BindIsStorageWarm(key)
}

func (c *isStorageWarm) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := boolDomain{}
	restrict := func(generator *gen.StateGenerator, isWarm bool) {
		key := c.key.GetVariable()
		c.key.BindTo(generator)
		if isWarm {
			generator.BindIsStorageWarm(key)
		} else {
			generator.BindIsStorageCold(key)
		}
	}
	return []TestValue{
		NewTestValue(property, domain, true, restrict),
		NewTestValue(property, domain, false, restrict),
	}
}

func (c *isStorageWarm) String() string {
	return fmt.Sprintf("warm(%v)", c.key)
}

func (c *isStorageWarm) ToSmt() string { return smtPredicate("storageWarm", c.key.ToSmt()) }

////////////////////////////////////////////////////////////
// Is Storage Cold

type isStorageCold struct {
	key BindableExpression[U256]
}

func IsStorageCold(key BindableExpression[U256]) Condition {
	return &isStorageCold{key}
}

func (c *isStorageCold) Check(s *st.State) (bool, error) {
	key, err := c.key.Eval(s)
	if err != nil {
		return false, err
	}
	return !s.Storage.IsWarm(key), nil
}

func (c *isStorageCold) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)
	generator.BindIsStorageCold(key)
}

func (c *isStorageCold) GetTestValues() []TestValue {
	return IsStorageWarm(c.key).GetTestValues()
}

func (c *isStorageCold) String() string {
	return fmt.Sprintf("cold(%v)", c.key)
}

func (c *isStorageCold) ToSmt() string { return smtNegatedPredicate("storageWarm", c.key.ToSmt()) }

////////////////////////////////////////////////////////////
// Storage Configuration

type storageConfiguration struct {
	config   tosca.StorageStatus
	key      BindableExpression[U256]
	newValue BindableExpression[U256]
}

func StorageConfiguration(config tosca.StorageStatus, key, newValue BindableExpression[U256]) Condition {
	return &storageConfiguration{config, key, newValue}
}

func (c *storageConfiguration) Check(s *st.State) (bool, error) {
	key, err := c.key.Eval(s)
	if err != nil {
		return false, err
	}
	newValue, err := c.newValue.Eval(s)
	if err != nil {
		return false, err
	}
	return gen.CheckStorageStatusConfig(c.config, s.Storage.GetOriginal(key), s.Storage.GetCurrent(key), newValue), nil
}

func (c *storageConfiguration) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)

	newValue := c.newValue.GetVariable()
	c.newValue.BindTo(generator)

	generator.BindStorageConfiguration(c.config, key, newValue)
}

func (c *storageConfiguration) GetTestValues() []TestValue {
	// For now, we only create the positive test case. It is assumed that all
	// storage configurations are covered by the specification.
	property := Property(c.String())
	domain := boolDomain{} // the domain is ignored
	restrict := func(generator *gen.StateGenerator, _ bool) {
		c.Restrict(generator)
	}
	return []TestValue{NewTestValue(property, domain, true, restrict)}
}

func (c *storageConfiguration) String() string {
	return fmt.Sprintf("StorageConfiguration(%v,%v,%v)", c.config, c.key, c.newValue)
}

func (c *storageConfiguration) ToSmt() string {
	return smtEnumerated("storageStatus", c.config, c.key.ToSmt(), c.newValue.ToSmt())
}

////////////////////////////////////////////////////////////
// Bind Transient Storage to non zero value

type bindTransientStorageToNonZero struct {
	key BindableExpression[U256]
}

func BindTransientStorageToNonZero(key BindableExpression[U256]) Condition {
	return &bindTransientStorageToNonZero{key}
}

func (c *bindTransientStorageToNonZero) Check(s *st.State) (bool, error) {
	key, err := c.key.Eval(s)
	if err != nil {
		return false, err
	}
	return !s.TransientStorage.IsZero(key), nil
}

func (c *bindTransientStorageToNonZero) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)
	generator.BindTransientStorageToNonZero(key)
}

func (c *bindTransientStorageToNonZero) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := boolDomain{}
	restrict := func(generator *gen.StateGenerator, isNonZero bool) {
		key := c.key.GetVariable()
		c.key.BindTo(generator)
		if isNonZero {
			generator.BindTransientStorageToNonZero(key)
		} else {
			generator.BindTransientStorageToZero(key)
		}
	}
	return []TestValue{
		NewTestValue(property, domain, true, restrict),
		NewTestValue(property, domain, false, restrict),
	}
}

func (c *bindTransientStorageToNonZero) String() string {
	return fmt.Sprintf("Transient storage at [%v] is bound to non zero", c.key)
}

func (c *bindTransientStorageToNonZero) ToSmt() string {
	return smtNegatedPredicate("transientStorageIsZero", c.key.ToSmt())
}

////////////////////////////////////////////////////////////
// Bind Transient Storage to zero value

type bindTransientStorageToZero struct {
	key BindableExpression[U256]
}

func BindTransientStorageToZero(key BindableExpression[U256]) Condition {
	return &bindTransientStorageToZero{key}
}

func (c *bindTransientStorageToZero) Check(s *st.State) (bool, error) {
	checked, err := (&bindTransientStorageToNonZero{c.key}).Check(s)
	return !checked, err
}

func (c *bindTransientStorageToZero) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)
	generator.BindTransientStorageToZero(key)
}

func (c *bindTransientStorageToZero) GetTestValues() []TestValue {
	return BindTransientStorageToNonZero(c.key).GetTestValues()
}

func (c *bindTransientStorageToZero) String() string {
	return fmt.Sprintf("Transient storage at [%v] is bound to zero", c.key)
}

func (c *bindTransientStorageToZero) ToSmt() string {
	return smtPredicate("transientStorageIsZero", c.key.ToSmt())
}

////////////////////////////////////////////////////////////
// Account Empty

type accountIsEmpty struct {
	address BindableExpression[U256]
}

func AccountIsEmpty(address BindableExpression[U256]) *accountIsEmpty {
	return &accountIsEmpty{address}
}

func (c *accountIsEmpty) Check(s *st.State) (bool, error) {
	address, err := c.address.Eval(s)
	if err != nil {
		return false, err
	}
	return s.Accounts.IsEmpty(NewAddress(address)), nil
}

func (c *accountIsEmpty) Restrict(generator *gen.StateGenerator) {
	address := c.address.GetVariable()
	c.address.BindTo(generator)
	generator.BindToAddressOfEmptyAccount(address)
}

func (c *accountIsEmpty) GetTestValues() []TestValue {
	property := Property(fmt.Sprintf("empty(%v)", c.address))
	restrict := func(generator *gen.StateGenerator, shouldBeEmpty bool) {
		if shouldBeEmpty {
			AccountIsEmpty(c.address).Restrict(generator)
		} else {
			AccountIsNotEmpty(c.address).Restrict(generator)
		}
	}
	return []TestValue{
		NewTestValue(property, boolDomain{}, true, restrict),
		NewTestValue(property, boolDomain{}, false, restrict),
	}
}

func (c *accountIsEmpty) String() string {
	return fmt.Sprintf("account_empty(%v)", c.address)
}

func (c *accountIsEmpty) ToSmt() string { return smtPredicate("accountEmpty", c.address.ToSmt()) }

////////////////////////////////////////////////////////////
// Address not empty

type accountIsNotEmpty struct {
	address BindableExpression[U256]
}

func AccountIsNotEmpty(address BindableExpression[U256]) *accountIsNotEmpty {
	return &accountIsNotEmpty{address}
}

func (c *accountIsNotEmpty) Check(s *st.State) (bool, error) {
	res, err := AccountIsEmpty(c.address).Check(s)
	return !res, err
}

func (c *accountIsNotEmpty) Restrict(generator *gen.StateGenerator) {
	address := c.address.GetVariable()
	c.address.BindTo(generator)
	generator.BindToAddressOfNonEmptyAccount(address)
}

func (c *accountIsNotEmpty) GetTestValues() []TestValue {
	return AccountIsEmpty(c.address).GetTestValues()
}

func (c *accountIsNotEmpty) String() string {
	return fmt.Sprintf("!account_empty(%v)", c.address)
}

func (c *accountIsNotEmpty) ToSmt() string {
	return smtNegatedPredicate("accountEmpty", c.address.ToSmt())
}

////////////////////////////////////////////////////////////
// Is Address Warm

type isAddressWarm struct {
	key BindableExpression[U256]
}

func IsAddressWarm(key BindableExpression[U256]) Condition {
	return &isAddressWarm{key}
}

func (c *isAddressWarm) Check(s *st.State) (bool, error) {
	key, err := c.key.Eval(s)
	if err != nil {
		return false, err
	}
	return s.Accounts.IsWarm(NewAddress(key)), nil
}

func (c *isAddressWarm) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)
	generator.BindToWarmAddress(key)
}

func (c *isAddressWarm) GetTestValues() []TestValue {
	property := Property(fmt.Sprintf("warm(%v)", c.key))
	return []TestValue{
		NewTestValue(property, boolDomain{}, true, restrictAccountWarmCold(c.key)),
	}
}

func (c *isAddressWarm) String() string {
	return fmt.Sprintf("account warm(%v)", c.key)
}

func (c *isAddressWarm) ToSmt() string { return smtPredicate("accountWarm", c.key.ToSmt()) }

////////////////////////////////////////////////////////////
// Is Address Cold

type isAddressCold struct {
	key BindableExpression[U256]
}

func IsAddressCold(key BindableExpression[U256]) Condition {
	return &isAddressCold{key}
}

func (c *isAddressCold) Check(s *st.State) (bool, error) {
	res, err := IsAddressWarm(c.key).Check(s)
	return !res, err
}

func (c *isAddressCold) Restrict(generator *gen.StateGenerator) {
	key := c.key.GetVariable()
	c.key.BindTo(generator)
	generator.BindToColdAddress(key)
}

func (c *isAddressCold) GetTestValues() []TestValue {
	property := Property(fmt.Sprintf("warm(%v)", c.key))
	return []TestValue{
		NewTestValue(property, boolDomain{}, false, restrictAccountWarmCold(c.key)),
	}
}

func (c *isAddressCold) String() string {
	return fmt.Sprintf("account_cold(%v)", c.key)
}

func (c *isAddressCold) ToSmt() string { return smtNegatedPredicate("accountWarm", c.key.ToSmt()) }

func restrictAccountWarmCold(bindKey BindableExpression[U256]) func(generator *gen.StateGenerator, isWarm bool) {
	return func(generator *gen.StateGenerator, isWarm bool) {
		key := bindKey.GetVariable()
		bindKey.BindTo(generator)
		if isWarm {
			generator.BindToWarmAddress(key)
		} else {
			generator.BindToColdAddress(key)
		}
	}
}

////////////////////////////////////////////////////////////
// Is Self Address

type isSelfAddress struct {
	address BindableExpression[U256]
}

func IsSelfAddress(address BindableExpression[U256]) Condition {
	return &isSelfAddress{address}
}

func (c *isSelfAddress) Check(s *st.State) (bool, error) {
	address, err := c.address.Eval(s)
	if err != nil {
		return false, err
	}
	return NewAddress(address) == s.CallContext.AccountAddress, nil
}

func (c *isSelfAddress) Restrict(generator *gen.StateGenerator) {
	address := c.address.GetVariable()
	c.address.BindTo(generator)
	generator.BindToSelfAddress(address)
}

func (c *isSelfAddress) GetTestValues() []TestValue {
	property := Property(c.String())
	restrict := func(generator *gen.StateGenerator, isSelf bool) {
		if isSelf {
			IsSelfAddress(c.address).Restrict(generator)
		} else {
			IsNotSelfAddress(c.address).Restrict(generator)
		}
	}
	return []TestValue{
		NewTestValue(property, boolDomain{}, true, restrict),
		NewTestValue(property, boolDomain{}, false, restrict),
	}
}

func (c *isSelfAddress) String() string {
	return fmt.Sprintf("self_address(%v)", c.address)
}

func (c *isSelfAddress) ToSmt() string {
	return smtPredicate("=", ToAddress(c.address).ToSmt(), SelfAddress().ToSmt())
}

////////////////////////////////////////////////////////////
// Is Not Self Address

type isNotSelfAddress struct {
	address BindableExpression[U256]
}

func IsNotSelfAddress(address BindableExpression[U256]) Condition {
	return &isNotSelfAddress{address}
}

func (c *isNotSelfAddress) Check(s *st.State) (bool, error) {
	res, err := IsSelfAddress(c.address).Check(s)
	return !res, err
}

func (c *isNotSelfAddress) Restrict(generator *gen.StateGenerator) {
	address := c.address.GetVariable()
	c.address.BindTo(generator)
	generator.BindToNonSelfAddress(address)
}

func (c *isNotSelfAddress) GetTestValues() []TestValue {
	return IsSelfAddress(c.address).GetTestValues()
}

func (c *isNotSelfAddress) String() string {
	return fmt.Sprintf("!self_address(%v)", c.address)
}

func (c *isNotSelfAddress) ToSmt() string {
	return smtNegatedPredicate("=", ToAddress(c.address).ToSmt(), SelfAddress().ToSmt())
}

////////////////////////////////////////////////////////////
// Is new contract

type isNewContract struct {
}

func IsNewContract() Condition {
	return &isNewContract{}
}

func (c *isNewContract) Check(s *st.State) (bool, error) {
	return s.IsNewContract, nil
}

func (c *isNewContract) Restrict(generator *gen.StateGenerator) {
	generator.MustBeNewContract()
}

func (c *isNewContract) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := boolDomain{}
	restrict := func(generator *gen.StateGenerator, isNewContract bool) {
		if isNewContract {
			generator.MustBeNewContract()
		} else {
			generator.MustNotBeNewContract()
		}
	}
	return []TestValue{
		NewTestValue(property, domain, true, restrict),
		NewTestValue(property, domain, false, restrict),
	}
}

func (c *isNewContract) String() string {
	return "isNewContract()"

}

func (c *isNewContract) ToSmt() string { return "isNewContract" }

////////////////////////////////////////////////////////////
// Is not new contract

type isNotNewContract struct {
}

func IsNotNewContract() Condition {
	return &isNotNewContract{}
}

func (c *isNotNewContract) Check(s *st.State) (bool, error) {
	res, err := IsNewContract().Check(s)
	return !res, err
}

func (c *isNotNewContract) Restrict(generator *gen.StateGenerator) {
	generator.MustNotBeNewContract()
}

func (c *isNotNewContract) GetTestValues() []TestValue {
	return IsNewContract().GetTestValues()
}

func (c *isNotNewContract) String() string {
	return "isNotNewContract()"
}

func (c *isNotNewContract) ToSmt() string { return "(not isNewContract)" }

////////////////////////////////////////////////////////////
// Has Self-Destructed

type hasSelfDestructed struct {
}

func HasSelfDestructed() Condition {
	return &hasSelfDestructed{}
}

func (c *hasSelfDestructed) Check(s *st.State) (bool, error) {
	return s.HasSelfDestructed, nil
}

func (c *hasSelfDestructed) Restrict(generator *gen.StateGenerator) {
	generator.MustBeSelfDestructed()
}

func (c *hasSelfDestructed) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := boolDomain{}
	restrict := func(generator *gen.StateGenerator, hasSelfDestructed bool) {
		if hasSelfDestructed {
			generator.MustBeSelfDestructed()
		} else {
			generator.MustNotBeSelfDestructed()
		}
	}
	return []TestValue{
		NewTestValue(property, domain, true, restrict),
		NewTestValue(property, domain, false, restrict),
	}
}

func (c *hasSelfDestructed) String() string {
	return "hasSelfDestructed()"
}

func (c *hasSelfDestructed) ToSmt() string { return "hasSelfDestructed" }

////////////////////////////////////////////////////////////
// Has Not Self-Destructed

type hasNotSelfDestructed struct {
}

func HasNotSelfDestructed() Condition {
	return &hasNotSelfDestructed{}
}

func (c *hasNotSelfDestructed) Check(s *st.State) (bool, error) {
	return !s.HasSelfDestructed, nil
}

func (c *hasNotSelfDestructed) Restrict(generator *gen.StateGenerator) {
	generator.MustNotBeSelfDestructed()
}

func (c *hasNotSelfDestructed) GetTestValues() []TestValue {
	return HasSelfDestructed().GetTestValues()
}

func (c *hasNotSelfDestructed) String() string {
	return "hasNotSelfDestructed()"
}

func (c *hasNotSelfDestructed) ToSmt() string { return "(not hasSelfDestructed)" }

////////////////////////////////////////////////////////////
// In Range 256 From Current Block

type inRange256FromCurrentBlock struct {
	blockNumber BindableExpression[U256]
}

func InRange256FromCurrentBlock(blockNumber BindableExpression[U256]) Condition {
	return &inRange256FromCurrentBlock{blockNumber}
}

func (c *inRange256FromCurrentBlock) Check(s *st.State) (bool, error) {
	paramBlockNumber, err := c.blockNumber.Eval(s)
	if err != nil {
		return false, err
	}
	if !paramBlockNumber.IsUint64() {
		return false, nil
	}
	uintParam := paramBlockNumber.Uint64()
	bottom := uint64(0)
	if s.BlockContext.BlockNumber > 256 {
		bottom = s.BlockContext.BlockNumber - 256
	}

	return bottom <= uintParam && uintParam < s.BlockContext.BlockNumber, nil
}

func (c *inRange256FromCurrentBlock) Restrict(generator *gen.StateGenerator) {
	paramVariable := c.blockNumber.GetVariable()
	c.blockNumber.BindTo(generator)
	generator.RestrictVariableToOneOfTheLast256Blocks(paramVariable)
}

func (c *inRange256FromCurrentBlock) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := BlockNumberOffsetDomain{}
	restrict := func(generator *gen.StateGenerator, offset int64) {
		paramVariable := c.blockNumber.GetVariable()
		c.blockNumber.BindTo(generator)
		generator.SetBlockNumberOffsetValue(paramVariable, offset)
	}
	testValues := []TestValue{}
	for _, value := range domain.SamplesForAll([]int64{}) {
		testValues = append(testValues, NewTestValue(property, domain, value, restrict))
	}
	return testValues
}

func (c *inRange256FromCurrentBlock) String() string {
	return c.blockNumber.String()
}

func (c *inRange256FromCurrentBlock) ToSmt() string {
	return smtPredicate("inRange256FromCurrentBlock", c.blockNumber.ToSmt())
}

////////////////////////////////////////////////////////////
// Out Of Range 256 From Current Block

type outOfRange256FromCurrentBlock struct {
	blockNumber BindableExpression[U256]
}

func OutOfRange256FromCurrentBlock(blockNumber BindableExpression[U256]) Condition {
	return &outOfRange256FromCurrentBlock{blockNumber}
}

func (c *outOfRange256FromCurrentBlock) Check(s *st.State) (bool, error) {
	res, err := InRange256FromCurrentBlock(c.blockNumber).Check(s)
	return !res, err
}

func (c *outOfRange256FromCurrentBlock) Restrict(generator *gen.StateGenerator) {
	paramVariable := c.blockNumber.GetVariable()
	c.blockNumber.BindTo(generator)
	generator.RestrictVariableToNoneOfTheLast256Blocks(paramVariable)
}

func (c *outOfRange256FromCurrentBlock) GetTestValues() []TestValue {
	return InRange256FromCurrentBlock(c.blockNumber).GetTestValues()
}

func (c *outOfRange256FromCurrentBlock) String() string {
	return c.blockNumber.String()
}

func (c *outOfRange256FromCurrentBlock) ToSmt() string {
	return smtNegatedPredicate("inRange256FromCurrentBlock", c.blockNumber.ToSmt())
}

////////////////////////////////////////////////////////////
////////////////////////////////////////////////////////////
// index Has a blob hash

type hasBlobHash struct {
	index BindableExpression[U256]
}

func HasBlobHash(blockNumber BindableExpression[U256]) Condition {
	return &hasBlobHash{blockNumber}
}

func (c *hasBlobHash) Check(s *st.State) (bool, error) {
	paramBlockNumber, err := c.index.Eval(s)
	if err != nil {
		return false, err
	}
	if !paramBlockNumber.IsUint64() {
		return false, nil
	}
	uintParam := paramBlockNumber.Uint64()
	return uintParam < uint64(len(s.TransactionContext.BlobHashes)), nil
}

func (c *hasBlobHash) Restrict(generator *gen.StateGenerator) {
	paramVariable := c.index.GetVariable()
	c.index.BindTo(generator)
	generator.IsPresentBlobHashIndex(paramVariable)
}

func (c *hasBlobHash) GetTestValues() []TestValue {
	property := Property(c.String())
	domain := boolDomain{}
	restrict := func(generator *gen.StateGenerator, hasBlobHash bool) {
		paramVariable := c.index.GetVariable()
		c.index.BindTo(generator)
		if hasBlobHash {
			generator.IsPresentBlobHashIndex(paramVariable)
		} else {
			generator.IsAbsentBlobHashIndex(paramVariable)
		}
	}
	testValues := []TestValue{
		NewTestValue(property, domain, true, restrict),
		NewTestValue(property, domain, false, restrict),
	}
	return testValues
}

func (c *hasBlobHash) String() string {
	return fmt.Sprintf("%v has BlobHash", c.index.String())
}

func (c *hasBlobHash) ToSmt() string { return smtPredicate("hasBlobHash", c.index.ToSmt()) }

////////////////////////////////////////////////////////////
// index does not have a blob hash

type hasNoBlobHash struct {
	index BindableExpression[U256]
}

func HasNoBlobHash(index BindableExpression[U256]) Condition {
	return &hasNoBlobHash{index}
}

func (c *hasNoBlobHash) Check(s *st.State) (bool, error) {
	res, err := HasBlobHash(c.index).Check(s)
	return !res, err
}

func (c *hasNoBlobHash) Restrict(generator *gen.StateGenerator) {
	paramVariable := c.index.GetVariable()
	c.index.BindTo(generator)
	generator.IsAbsentBlobHashIndex(paramVariable)
}

func (c *hasNoBlobHash) GetTestValues() []TestValue {
	return HasBlobHash(c.index).GetTestValues()
}

func (c *hasNoBlobHash) String() string {
	return fmt.Sprintf("%v does not have BlobHash", c.index.String())
}

func (c *hasNoBlobHash) ToSmt() string { return smtNegatedPredicate("hasBlobHash", c.index.ToSmt()) }

////////////////////////////////////////////////////////////////////////////////
// callee account contains a delegation designator in code

type containsDelegationDesignation struct {
	address BindableExpression[U256]
	state   DelegationDesignatorState
}

// ConstraintDelegationDesignator is a condition where the Code of the account
// at the given address has designator to a warm delegate, a cold delegate or
// no delegate at all.
// see https://eips.ethereum.org/EIPS/eip-7702
func ConstraintDelegationDesignator(address BindableExpression[U256], state DelegationDesignatorState) Condition {
	return &containsDelegationDesignation{
		address: address,
		state:   state,
	}
}

func (c *containsDelegationDesignation) Check(s *st.State) (bool, error) {
	key, err := c.address.Eval(s)
	if err != nil {
		return false, err
	}

	account := s.Accounts.GetAccount(NewAddress(key))
	delegateAddress, isDelegated := ParseDelegationDesignator(account.Code)
	switch c.state {
	case NoDelegationDesignation:
		return !isDelegated, nil
	case WarmDelegationDesignation:
		return isDelegated && s.Accounts.IsWarm(delegateAddress), nil
	case ColdDelegationDesignation:
		return isDelegated && !s.Accounts.IsWarm(delegateAddress), nil
	default:
		panic("unknown DelegationDesignatorState")
	}
}

func (c *containsDelegationDesignation) GetTestValues() []TestValue {
	property := Property(fmt.Sprintf("DelegationDesignator(%v)", c.address))
	domain := DelegationDesignatorDomain{}
	restrict := func(generator *gen.StateGenerator, state DelegationDesignatorState) {
		v := c.address.GetVariable()
		c.address.BindTo(generator)

		switch state {
		case NoDelegationDesignation:
			generator.BindToAddressOfNotDelegatingAccount(v)
		case WarmDelegationDesignation:
			generator.BindToAddressOfDelegatingAccount(v, tosca.WarmAccess)
		case ColdDelegationDesignation:
			generator.BindToAddressOfDelegatingAccount(v, tosca.ColdAccess)
		}
	}
	return []TestValue{
		NewTestValue(property, domain, c.state, restrict),
		NewTestValue(property, domain, domain.SomethingNotEqual(c.state), restrict),
	}
}

func (c *containsDelegationDesignation) Restrict(*gen.StateGenerator) {
	panic("not needed")
}

func (c *containsDelegationDesignation) String() string {
	switch c.state {
	case NoDelegationDesignation:
		return fmt.Sprintf("%v does not delegate code", c.address)
	case WarmDelegationDesignation:
		return fmt.Sprintf("%v is delegating code to a warm address", c.address)
	case ColdDelegationDesignation:
		return fmt.Sprintf("%v is delegating code to a cold address", c.address)
	default:
		return "unknown DelegationDesignatorState"
	}
}

func (c *containsDelegationDesignation) ToSmt() string {
	return smtEnumerated("delegationDesignation", c.state, c.address.ToSmt())
}
