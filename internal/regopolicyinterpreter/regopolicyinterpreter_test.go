package regopolicyinterpreter

import (
	_ "embed"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"testing/quick"
	"time"
)

const (
	maxValue          = 1000
	maxNumberOfPairs  = 30
	stringLength      = 10
	maxNumberOfFields = 30
	maxArrayLength    = 10
	maxObjectDepth    = 4
)

var testRand *rand.Rand
var uniqueStrings map[string]struct{}

func init() {
	seed := time.Now().Unix()
	if seedStr, ok := os.LookupEnv("SEED"); ok {

		if parsedSeed, err := strconv.ParseInt(seedStr, 10, 64); err != nil {
			fmt.Fprintf(os.Stderr, "failed to parse seed: %d\n", seed)
		} else {
			seed = parsedSeed
		}
	}
	testRand = rand.New(rand.NewSource(seed))
	fmt.Fprintf(os.Stdout, "regopolicyinterpreter_test seed: %d\n", seed)
	uniqueStrings = make(map[string]struct{})
}

func Test_copyObject(t *testing.T) {
	f := func(orig testObject) bool {
		copy, err := copyObject(orig)
		if err != nil {
			t.Error(err)
			return false
		}

		return assertObjectsEqual(orig, copy)
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 1000, Rand: testRand}); err != nil {
		t.Errorf("Test_copyObject: %v", err)
	}
}

func Test_copyObject_Nil(t *testing.T) {
	objCopy, err := copyObject(nil)
	if err == nil {
		t.Fatal("expected an error when copying nil data")
	}

	if objCopy != nil {
		t.Fatalf("expected a nil copy, got %v", objCopy)
	}
}

func Test_copyObject_MarshalError(t *testing.T) {
	objCopy, err := copyObject(map[string]interface{}{"unsupported": make(chan int)})
	if err == nil {
		t.Fatal("expected an error when the data cannot be marshalled")
	}

	if objCopy != nil {
		t.Fatalf("expected a nil copy, got %v", objCopy)
	}
}

func Test_NewRegoPolicyInterpreter_NilData(t *testing.T) {
	rego, err := NewRegoPolicyInterpreter("package policy\n\nallow := {\"allowed\": true}\n", nil)
	if err == nil {
		t.Fatal("expected an error when creating an interpreter with nil data")
	}

	if rego != nil {
		t.Fatal("expected no interpreter when creating one with nil data")
	}
}

func Test_NewRegoPolicyInterpreter_EmptyData(t *testing.T) {
	rego, err := NewRegoPolicyInterpreter("package policy\n\nallow := {\"allowed\": true}\n", map[string]interface{}{})
	if err != nil {
		t.Fatalf("unable to create an interpreter: %v", err)
	}

	result, err := rego.Query("data.policy.allow", map[string]interface{}{})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}

	allowed, err := result.Bool("allowed")
	if err != nil {
		t.Fatal(err)
	}

	if !allowed {
		t.Fatal("expected the policy to allow")
	}
}

func Test_copyValue(t *testing.T) {
	f := func(orig testValue) bool {
		valueCopy, err := copyValue(orig.value)
		if err != nil {
			t.Error(err)
			return false
		}

		return assertValuesEqual(orig.value, valueCopy)
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 1000, Rand: testRand}); err != nil {
		t.Errorf("Test_copyValue: %v", err)
	}
}

func Test_copyRegoMetadata(t *testing.T) {
	f := func(orig testRegoMetadata) bool {
		copy, err := copyRegoMetadata(regoMetadata(orig))
		if err != nil {
			t.Error(err)
			return false
		}

		if len(orig) != len(copy) {
			t.Errorf("original and copy have different number of objects: %d != %d", len(orig), len(copy))
			return false
		}

		for name, origObject := range orig {
			if copyObject, ok := copy[name]; ok {
				if !assertMetadataValueEqual(t, origObject, copyObject) {
					t.Errorf("original and copy differ on key %s", name)
					return false
				}
			} else {
				t.Errorf("copy missing object %s", name)
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 30, Rand: testRand}); err != nil {
		t.Errorf("Test_copyRegoMetadata: %v", err)
	}
}

//go:embed test.rego
var testCode string

func Test_Bool(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(p intPair) bool {
		result, err := getResult(rego, p, "is_greater_than")
		if err != nil {
			t.Error(err)
			return false
		}

		expected := p.a >= p.b
		actual, err := result.Bool("result")
		if err != nil {
			t.Error(err)
			return false
		}

		if actual != expected {
			actualRaw, _ := result.Value("result")
			t.Errorf("received unexpected result: %d >= %d = %v", p.a, p.b, actualRaw)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 1000, Rand: testRand}); err != nil {
		t.Errorf("Test_Bool: %v", err)
	}
}

func Test_Int(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(p intPair) bool {
		result, err := getResult(rego, p, "add")
		if err != nil {
			t.Error(err)
			return false
		}

		expected := p.a + p.b
		actual, err := result.Int("result")
		if err != nil {
			t.Errorf("error retrieving int value: %v", err)
			return false
		}

		if actual != expected {
			t.Errorf("received unexpected result: %d + %d = %d", p.a, p.b, actual)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 1000, Rand: testRand}); err != nil {
		t.Errorf("Test_Int: %v", err)
	}
}

func Test_Float(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(ip intPair) bool {
		p := ip.toFloat()
		input := map[string]interface{}{"a": p.a, "b": p.b}
		result, err := rego.Query("data.test.add", input)
		if err != nil {
			t.Errorf("received error when trying to query rego: %v", err)
			return false
		}

		if result.IsEmpty() {
			t.Error("received empty result from query")
			return false
		}

		expected := p.a + p.b
		actual, err := result.Float("result")
		if err != nil {
			t.Errorf("error retrieving int value: %v", err)
			return false
		}

		if !approxEqual(actual, expected) {
			t.Errorf("received unexpected result: %f + %f = %f", p.a, p.b, actual)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 1000, Rand: testRand}); err != nil {
		t.Errorf("Test_Int: %v", err)
	}
}

func Test_String(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(ip intPair) bool {
		p := ip.toString()
		input := map[string]interface{}{"a": p.a, "b": p.b}
		result, err := rego.Query("data.test.add", input)
		if err != nil {
			t.Errorf("received error when trying to query rego: %v", err)
			return false
		}

		if result.IsEmpty() {
			t.Error("received empty result from query")
			return false
		}

		expected := p.a + "+" + p.b
		actual, err := result.String("result")

		if err != nil {
			t.Error(err)
			return false
		}

		if actual != expected {
			t.Errorf("received unexpected result: %s = %s", expected, actual)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 1000, Rand: testRand}); err != nil {
		t.Errorf("Test_Int: %v", err)
	}
}

func Test_Metadata_Add(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(p intPair, name metadataName) bool {
		err = createLists(rego, p, name)
		if err != nil {
			t.Error(err)
			return false
		}

		greater := make([]int, 1)
		lesser := make([]int, 1)
		if p.a >= p.b {
			greater[0] = p.a
			lesser[0] = p.b
		} else {
			greater[0] = p.b
			lesser[0] = p.a
		}

		err = assertListEqual(rego, name, "lesser", lesser)
		if err != nil {
			t.Error(err)
			return false
		}

		err = assertListEqual(rego, name, "greater", greater)
		if err != nil {
			t.Error(err)
			return false
		}

		err = createLists(rego, p, name)
		if err == nil {
			t.Errorf("did not expect to be able to call create twice")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100, Rand: testRand}); err != nil {
		t.Errorf("Test_Metadata_Add: %v", err)
	}
}

func Test_Metadata_Update(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(pairs intPairArray, name metadataName) bool {
		greater := make([]int, len(pairs))
		lesser := make([]int, len(pairs))

		for i, pair := range pairs {
			err = appendLists(rego, pair, name)
			if err != nil {
				t.Error(err)
				return false
			}

			if pair.a >= pair.b {
				greater[i], lesser[i] = pair.a, pair.b
			} else {
				greater[i], lesser[i] = pair.b, pair.a
			}
		}

		err = assertListEqual(rego, name, "lesser", lesser)
		if err != nil {
			t.Error(err)
			return false
		}

		err = assertListEqual(rego, name, "greater", greater)
		if err != nil {
			t.Error(err)
			return false
		}

		err = createLists(rego, pairs[0], name)
		if err == nil {
			t.Errorf("did not expect to be able to call create after update")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100, Rand: testRand}); err != nil {
		t.Errorf("Test_Metadata_Update: %v", err)
	}
}

func Test_Metadata_Remove(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(pairs intPairArray, name metadataName) bool {
		expected := 0
		for _, pair := range pairs {
			err = appendLists(rego, pair, name)
			if err != nil {
				t.Error(err)
				return false
			}

			if pair.a >= pair.b {
				expected += pair.a - pair.b
			} else {
				expected += pair.b - pair.a
			}
		}

		err = computeGap(rego, name, expected)
		if err != nil {
			t.Error(err)
			return false
		}

		err = createLists(rego, pairs[0], name)
		if err != nil {
			t.Errorf("expected to be able to call create after compute_gap")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100, Rand: testRand}); err != nil {
		t.Errorf("Test_Metadata_Remove: %v", err)
	}
}

func Test_Metadata_SaveRestore(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(pairs1before, pairs1after intPairArray, name1 metadataName, pairs2before, pairs2after intPairArray, name2 metadataName) bool {
		if name1 == name2 {
			t.Fatalf("generated two identical names: %s", name1)
		}

		err := appendAll(rego, pairs1before, name1)
		if err != nil {
			t.Errorf("error appending pairs1before: %v", err)
			return false
		}
		err = appendAll(rego, pairs2before, name2)
		if err != nil {
			t.Errorf("error appending pairs2before: %v", err)
			return false
		}

		saved, err := rego.SaveMetadata()
		if err != nil {
			t.Errorf("unable to save metadata: %v", err)
			return false
		}

		beforeSum1 := getExpectedGapFromPairs(pairs1before)
		err = computeGap(rego, name1, beforeSum1)
		if err != nil {
			t.Error(err)
			return false
		}

		beforeSum2 := getExpectedGapFromPairs(pairs2before)
		err = computeGap(rego, name2, beforeSum2)
		if err != nil {
			t.Error(err)
			return false
		}

		// computeGap would have cleared the list, so we restore it.
		err = rego.RestoreMetadata(saved)
		if err != nil {
			t.Errorf("unable to restore metadata: %v", err)
			return false
		}

		err = appendAll(rego, pairs1after, name1)
		if err != nil {
			t.Errorf("error appending pairs1after: %v", err)
			return false
		}

		err = appendAll(rego, pairs2after, name2)
		if err != nil {
			t.Errorf("error appending pairs2after: %v", err)
			return false
		}

		afterSum1 := beforeSum1 + getExpectedGapFromPairs(pairs1after)
		err = computeGap(rego, name1, afterSum1)
		if err != nil {
			t.Error(err)
			return false
		}

		afterSum2 := beforeSum2 + getExpectedGapFromPairs(pairs2after)
		err = computeGap(rego, name2, afterSum2)
		if err != nil {
			t.Error(err)
			return false
		}

		err = rego.RestoreMetadata(saved)
		if err != nil {
			t.Errorf("unable to restore metadata: %v", err)
			return false
		}

		err = computeGap(rego, name1, beforeSum1)
		if err != nil {
			t.Errorf("computeGap failed for name1 after restore: %v", err)
			return false
		}

		err = computeGap(rego, name2, beforeSum2)
		if err != nil {
			t.Errorf("computeGap failed for name2 after restore: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100, Rand: testRand}); err != nil {
		t.Errorf("Test_Metadata_SaveRestore: %v", err)
	}
}

//go:embed module.rego
var moduleCode string

func Test_Module(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	rego.AddModule("module.rego", &RegoModule{Namespace: "module", Code: moduleCode})

	if rego.compiledModules != nil {
		t.Fatal("adding a module should clear the compiled artifacts")
	}

	f := func(p intPair) bool {
		result, err := getResult(rego, p, "subtract")
		if err != nil {
			t.Error(err)
			return false
		}

		expected := p.a - p.b
		if actual, err := result.Int("result"); err == nil {
			if actual != expected {
				t.Errorf("received invalid result %d - %d = %d", p.a, p.b, actual)
				return false
			}
		} else {
			t.Errorf("error retrieving result: %v", err)
			return false
		}

		return true
	}

	if err = quick.Check(f, &quick.Config{MaxCount: 100, Rand: testRand}); err != nil {
		t.Errorf("Test_Module_Compiled: %v", err)
	}

	rego.RemoveModule("module.rego")

	if _, ok := rego.modules["module.rego"]; ok {
		t.Errorf("Module still present after remove")
	}

	if rego.compiledModules != nil {
		t.Errorf("removing a module should clear the compiled artifacts")
	}

	p := generateIntPair(testRand)
	if _, err := getResult(rego, p, "subtract"); err == nil {
		t.Errorf("able to call subtract after module has been removed")
	}

}

func Test_Set(t *testing.T) {
	rego, err := setupRego()
	if err != nil {
		t.Fatal(err)
	}

	f := func(name metadataName, valuesToInsert testArray, nonExistantValue testArray) bool {
		uniqueValuesToInsert := make([]interface{}, 0, len(valuesToInsert))
		for _, v := range valuesToInsert {
			if !slices.ContainsFunc(uniqueValuesToInsert, func(e interface{}) bool {
				return reflect.DeepEqual(e, v)
			}) {
				uniqueValuesToInsert = append(uniqueValuesToInsert, v)
			}
		}

		for _, v := range uniqueValuesToInsert {
			contains, err := setContains(rego, name, v)

			if err != nil {
				t.Errorf("error checking if set contains value %v: %v", v, err)
				return false
			}
			if contains {
				t.Errorf("set unexpectedly contains value %v before we added it", v)
				return false
			}
			if err = setAdd(rego, name, v); err != nil {
				t.Errorf("error adding value %v to set: %v", v, err)
				return false
			}
			contains, err = setContains(rego, name, v)
			if err != nil {
				t.Errorf("error checking if set contains value %v: %v", v, err)
				return false
			}
			if !contains {
				t.Errorf("set does not contain value %v after we added it", v)
				return false
			}
		}

		set, err := getSet(rego, name)
		if err != nil {
			t.Errorf("error retrieving set: %v", err)
			return false
		}

		if !assertArraysEqualsUnordered(uniqueValuesToInsert, set) {
			t.Errorf("set does not match inserted values: %v != %v", set, uniqueValuesToInsert)
			assertArraysEqualsUnordered(uniqueValuesToInsert, set)
			return false
		}

		for _, v := range nonExistantValue {
			if slices.ContainsFunc(valuesToInsert, func(e interface{}) bool {
				return reflect.DeepEqual(e, v)
			}) {
				continue
			}

			contains, err := setContains(rego, name, v)
			if err != nil {
				t.Errorf("error checking if set contains value %v: %v", v, err)
				return false
			}
			if contains {
				t.Errorf("set unexpectedly contains value %v", v)
				return false
			}
			if err = setRemove(rego, name, v); err != nil {
				t.Errorf("error removing non-existant value %v from set: %v", v, err)
				return false
			}
		}

		set, err = getSet(rego, name)
		if err != nil {
			t.Errorf("error retrieving set: %v", err)
			return false
		}

		if !assertArraysEqualsUnordered(uniqueValuesToInsert, set) {
			t.Errorf("set does not match inserted values after removing non-existant values: %v != %v", set, uniqueValuesToInsert)
			return false
		}

		for _, v := range uniqueValuesToInsert {
			err = setAdd(rego, name, v)
			if err != nil {
				t.Errorf("error adding value %v to set: %v", v, err)
				return false
			}
		}

		set, err = getSet(rego, name)
		if err != nil {
			t.Errorf("error retrieving set: %v", err)
			return false
		}

		if !assertArraysEqualsUnordered(uniqueValuesToInsert, set) {
			t.Errorf("set does not match inserted values after inserting duplicate values: %v != %v", set, uniqueValuesToInsert)
			return false
		}

		for _, v := range uniqueValuesToInsert {
			err = setRemove(rego, name, v)
			if err != nil {
				t.Errorf("error removing value %v from set: %v", v, err)
				return false
			}
			contains, err := setContains(rego, name, v)
			if err != nil {
				t.Errorf("error checking if set contains value %v: %v", v, err)
				return false
			}
			if contains {
				t.Errorf("set still contains value %v after we removed it", v)
				return false
			}
		}

		set, err = getSet(rego, name)
		if err != nil {
			t.Errorf("error retrieving set: %v", err)
			return false
		}

		if len(set) != 0 {
			t.Errorf("set is not empty after removing all values: %v", set)
			return false
		}
		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100, Rand: testRand}); err != nil {
		t.Errorf("quick.Check failed: %v", err)
	}
}

// fixtures

func setupRego() (*RegoPolicyInterpreter, error) {
	rego, err := NewRegoPolicyInterpreter(testCode, map[string]interface{}{})
	if err != nil {
		return nil, fmt.Errorf("unable to create an interpreter: %w", err)
	}

	err = rego.Compile()
	if err != nil {
		return nil, fmt.Errorf("unable to compile rego: %w", err)
	}

	return rego, nil
}

func approxEqual(a float64, b float64) bool {
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff < 1e-5
}

type intPair struct {
	a int
	b int
}

type intPairArray []intPair

type floatPair struct {
	a float64
	b float64
}

type stringPair struct {
	a string
	b string
}

func (p intPair) toFloat() floatPair {
	return floatPair{
		a: float64(p.a) / float64(maxValue),
		b: float64(p.b) / float64(maxValue),
	}
}

func (p intPair) toString() stringPair {
	return stringPair{
		a: strconv.Itoa(p.a),
		b: strconv.Itoa(p.b),
	}
}

func generateIntPair(r *rand.Rand) intPair {
	a := r.Intn(maxValue) + 1
	b := maxValue - a
	return intPair{a, b}
}

func (intPair) Generate(r *rand.Rand, _ int) reflect.Value {
	p := generateIntPair(r)
	return reflect.ValueOf(p)
}

func (intPairArray) Generate(r *rand.Rand, _ int) reflect.Value {
	numPairs := r.Intn(maxNumberOfPairs-10) + 10
	pairs := make([]intPair, numPairs)
	for i := 0; i < numPairs; i++ {
		pairs[i] = generateIntPair(r)
	}
	return reflect.ValueOf(pairs)
}

type metadataName string

func (metadataName) Generate(r *rand.Rand, _ int) reflect.Value {
	value := metadataName(uniqueString(r))
	return reflect.ValueOf(value)
}

type testValue struct {
	value interface{}
}
type testArray []interface{}
type testObject map[string]interface{}
type testRegoMetadata regoMetadata

type testValueType int

const (
	testValueObject testValueType = iota
	testValueArray
	testValueString
	testValueFloat
	testValueBool
	testValueNull
)

func generateValue(r *rand.Rand, depth int) interface{} {
	choices := []testValueType{testValueString, testValueBool, testValueNull}
	if depth < maxObjectDepth {
		choices = append(choices, testValueObject, testValueArray)
	}

	switch choices[r.Intn(len(choices))] {
	case testValueObject:
		return generateObject(r, depth+1)

	case testValueArray:
		return generateArray(r, depth+1)

	case testValueString:
		return randString(r)

	// case testValueFloat:
	// 	return r.Float64()

	case testValueBool:
		return r.Intn(2) == 1

	case testValueNull:
		return nil

	default:
		panic("invalid test value type")
	}
}

func generateArray(r *rand.Rand, depth int) testArray {
	numElements := r.Intn(maxArrayLength)
	values := make(testArray, numElements)
	for i := 0; i < numElements; i++ {
		values[i] = generateValue(r, depth+1)
	}
	return values
}

func generateObject(r *rand.Rand, depth int) testObject {
	result := make(testObject)
	numFields := r.Intn(maxNumberOfFields)
	for f := 0; f < numFields; f++ {
		name := uniqueString(r)
		result[name] = generateValue(r, depth)
	}

	return result
}

func (testValue) Generate(r *rand.Rand, _ int) reflect.Value {
	value := testValue{value: generateValue(r, 0)}
	return reflect.ValueOf(value)
}

func (testArray) Generate(r *rand.Rand, _ int) reflect.Value {
	value := generateArray(r, 0)
	return reflect.ValueOf(value)
}

func (testObject) Generate(r *rand.Rand, _ int) reflect.Value {
	value := generateObject(r, 0)
	return reflect.ValueOf(value)
}

func (testRegoMetadata) Generate(r *rand.Rand, _ int) reflect.Value {
	numObjects := r.Intn(maxNumberOfFields)
	numSets := r.Intn(maxNumberOfFields)
	metadata := make(testRegoMetadata)
	for i := 0; i < numObjects; i++ {
		name := uniqueString(r)
		metadata[name] = regoMetadataMap(generateObject(r, 0))
	}
	for i := 0; i < numSets; i++ {
		name := uniqueString(r)
		metadata[name] = regoMetadataSet(generateArray(r, 0))
	}
	return reflect.ValueOf(metadata)
}

func getResult(r *RegoPolicyInterpreter, p intPair, rule string) (RegoQueryResult, error) {
	input := map[string]interface{}{"a": p.a, "b": p.b}
	result, err := r.Query("data.test."+rule, input)
	if err != nil {
		return nil, fmt.Errorf("received error when trying to query rego: %w", err)
	}

	if result.IsEmpty() {
		return nil, errors.New("received empty result from query")
	}

	return result, nil
}

func createLists(r *RegoPolicyInterpreter, p intPair, name metadataName) error {
	input := map[string]interface{}{"a": p.a, "b": p.b, "name": string(name)}
	result, err := r.Query("data.test.create", input)
	if err != nil {
		return fmt.Errorf("received error when trying to query rego: %w", err)
	}

	if result.IsEmpty() {
		return errors.New("received empty result from query")
	}

	success, err := result.Bool("success")
	if err != nil {
		return err
	}

	if !success {
		return errors.New("create query failed unexpectedly")
	}

	return nil
}

func appendLists(r *RegoPolicyInterpreter, p intPair, name metadataName) error {
	input := map[string]interface{}{"a": p.a, "b": p.b, "name": string(name)}
	result, err := r.Query("data.test.append", input)
	if err != nil {
		return fmt.Errorf("received error when trying to query rego: %w", err)
	}

	if result.IsEmpty() {
		return errors.New("received empty result from query")
	}

	success, err := result.Bool("success")
	if err != nil {
		return err
	}

	if !success {
		return errors.New("update query failed unexpectedly")
	}

	return nil
}

func appendAll(r *RegoPolicyInterpreter, pairs intPairArray, name metadataName) error {
	for _, pair := range pairs {
		if err := appendLists(r, pair, name); err != nil {
			return fmt.Errorf("error appending pair %v: %w", pair, err)
		}
	}
	return nil
}

func getExpectedGapFromPairs(pairs intPairArray) int {
	expected := 0
	for _, pair := range pairs {
		if pair.a >= pair.b {
			expected += pair.a - pair.b
		} else {
			expected += pair.b - pair.a
		}
	}
	return expected
}

func computeGap(r *RegoPolicyInterpreter, name metadataName, expected int) error {
	input := map[string]interface{}{"name": string(name)}
	result, err := r.Query("data.test.compute_gap", input)
	if err != nil {
		return fmt.Errorf("received error when trying to query rego: %w", err)
	}

	if result.IsEmpty() {
		return errors.New("received empty result from query")
	}

	actual, err := result.Int("result")
	if err != nil {
		return fmt.Errorf("error obtaining result: %w", err)
	}

	if actual != expected {
		return fmt.Errorf("expected %d, received %d", expected, actual)
	}

	return nil
}

func setAdd(r *RegoPolicyInterpreter, name metadataName, value interface{}) error {
	input := map[string]interface{}{"name": string(name), "value": value}
	result, err := r.Query("data.test.setAdd", input)
	if err != nil {
		return fmt.Errorf("received error when trying to query rego: %w", err)
	}

	success, err := result.Bool("success")
	if err != nil {
		return errors.New("Expected result.success to be a bool")
	}

	if !success {
		return errors.New("set_add query failed unexpectedly")
	}

	return nil
}

func setRemove(r *RegoPolicyInterpreter, name metadataName, value interface{}) error {
	input := map[string]interface{}{"name": string(name), "value": value}
	result, err := r.Query("data.test.setRemove", input)
	if err != nil {
		return fmt.Errorf("received error when trying to query rego: %w", err)
	}

	success, err := result.Bool("success")
	if err != nil {
		return errors.New("Expected result.success to be a bool")
	}

	if !success {
		return errors.New("set_remove query failed unexpectedly")
	}

	return nil
}

func setContains(r *RegoPolicyInterpreter, name metadataName, value interface{}) (bool, error) {
	input := map[string]interface{}{"name": string(name), "value": value}
	result, err := r.Query("data.test.setContains", input)
	if err != nil {
		return false, fmt.Errorf("received error when trying to query rego: %w", err)
	}

	contains, err := result.Bool("result")
	if err != nil {
		return false, errors.New("Expected result.result to be a bool")
	}

	return contains, nil
}

func getSet(r *RegoPolicyInterpreter, name metadataName) ([]interface{}, error) {
	input := map[string]interface{}{"name": string(name)}
	result, err := r.Query("data.test.getSet", input)
	if err != nil {
		return nil, fmt.Errorf("received error when trying to query rego: %w", err)
	}

	set, err := result.Array("result")
	if err != nil {
		return nil, errors.New("Expected result.result to be an array")
	}

	return set, nil
}

func assertListEqual(r *RegoPolicyInterpreter, name metadataName, key string, expectedValues []int) error {
	rawValues, err := r.GetMetadataMapValue(string(name), key)
	if err != nil {
		return fmt.Errorf("unable to get metadata list %s: %w", name, err)
	}

	actualValues := make([]int, len(expectedValues))
	if values, ok := rawValues.([]interface{}); ok {
		if len(values) != len(expectedValues) {
			return fmt.Errorf("incorrect array length: %d != %d", len(values), len(expectedValues))
		}

		for i, value := range values {
			if number, ok := value.(float64); ok {
				actualValues[i] = int(number)
			} else {
				return fmt.Errorf("cannot cast %v to float64", value)
			}
		}
	} else {
		return errors.New("cannot cast raw values to array")
	}

	for i, actual := range actualValues {
		if actual != expectedValues[i] {
			return fmt.Errorf("a[%d] != e[%d] (%d != %d)", i, i, actual, expectedValues[i])
		}
	}

	return nil
}

func randChar(r *rand.Rand) byte {
	charset := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	return charset[r.Intn(len(charset))]
}

func randString(r *rand.Rand) string {
	charset := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	chars := make([]byte, stringLength)
	chars[0] = randChar(r)
	for i := 1; i < stringLength; i++ {
		chars[i] = charset[r.Intn(len(charset))]
	}
	return string(chars)
}

func uniqueString(r *rand.Rand) string {
	for {
		s := randString(r)

		if _, ok := uniqueStrings[s]; !ok {
			uniqueStrings[s] = struct{}{}
			return s
		}
	}
}

func assertValuesEqual(lhs interface{}, rhs interface{}) bool {
	if reflect.DeepEqual(lhs, rhs) {
		return true
	}

	if lhsObject, ok := lhs.(testObject); ok {
		if rhsObject, ok := rhs.(testObject); ok {
			return assertObjectsEqual(lhsObject, rhsObject)
		} else if rhsObject, ok := rhs.(map[string]interface{}); ok {
			return assertObjectsEqual(lhsObject, rhsObject)
		} else {
			return false
		}
	}

	if lhsArray, ok := lhs.(testArray); ok {
		if rhsArray, ok := rhs.(testArray); ok {
			return assertArraysEqual(lhsArray, rhsArray)
		} else if rhsArray, ok := rhs.([]interface{}); ok {
			return assertArraysEqual(lhsArray, rhsArray)
		} else {
			return false
		}
	}

	if lhsString, ok := lhs.(string); ok {
		if rhsString, ok := rhs.(string); ok {
			return lhsString == rhsString
		} else {
			return false
		}
	}

	if lhsFloat, ok := lhs.(float64); ok {
		if rhsFloat, ok := rhs.(float64); ok {
			return lhsFloat == rhsFloat
		} else {
			return false
		}
	}

	if lhsBool, ok := lhs.(bool); ok {
		if rhsBool, ok := rhs.(bool); ok {
			return lhsBool == rhsBool
		} else {
			return false
		}
	}

	if lhs == nil && rhs == nil {
		return true
	}

	return false
}

func assertArraysEqual(lhs testArray, rhs testArray) bool {
	if len(lhs) != len(rhs) {
		return false
	}

	for i := range lhs {
		if !assertValuesEqual(lhs[i], rhs[i]) {
			return false
		}
	}

	return true
}

func assertArraysEqualsUnordered(lhs testArray, rhs testArray) bool {
	if len(lhs) != len(rhs) {
		return false
	}

	if assertArraysEqual(lhs, rhs) {
		return true
	}

	used := make([]bool, len(rhs))
	for _, lhsValue := range lhs {
		rhsIndex := -1
		for i, rhsValue := range rhs {
			if !used[i] && assertValuesEqual(lhsValue, rhsValue) {
				rhsIndex = i
				break
			}
		}
		if rhsIndex == -1 {
			return false
		}
		used[rhsIndex] = true
	}

	return true
}

func assertObjectsEqual(lhs testObject, rhs testObject) bool {
	if len(lhs) != len(rhs) {
		return false
	}

	for key, lhsValue := range lhs {
		if rhsValue, ok := lhs[key]; ok {
			if !assertValuesEqual(lhsValue, rhsValue) {
				return false
			}
		} else {
			return false
		}
	}

	return true
}

func assertMetadataValueEqual(t *testing.T, lhs interface{}, rhs interface{}) bool {
	t.Helper()
	if lhsMap, ok := lhs.(regoMetadataMap); ok {
		if rhsMap, ok := rhs.(regoMetadataMap); ok {
			return assertObjectsEqual(testObject(lhsMap), testObject(rhsMap))
		} else {
			return false
		}
	} else if lhsSet, ok := lhs.(regoMetadataSet); ok {
		if rhsSet, ok := rhs.(regoMetadataSet); ok {
			return assertArraysEqualsUnordered(testArray(lhsSet), testArray(rhsSet))
		} else {
			return false
		}
	} else {
		t.Errorf("lhs (type %v) passed to assertMetadataValueEqual is not a valid rego metadata value", reflect.TypeOf(lhs))
		return false
	}
}
