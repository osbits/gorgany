package validator

import (
	"reflect"
	"runtime"
	"testing"

	goValidator "github.com/go-playground/validator/v10"
	error2 "github.com/osbits/gorgany/v2/err"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cyclicNode struct {
	Name     string                 `json:"name" validate:"required"`
	Next     *cyclicNode            `json:"next"`
	Any      any                    `json:"any"`
	Children []*cyclicNode          `json:"children" validate:"max=10,dive,required"`
	ByName   map[string]*cyclicNode `json:"by_name" validate:"omitempty,dive"`
	Values   []cyclicNode           `json:"values" validate:"dive"`

	Plain  []*cyclicNode `json:"plain"`
	Parent *cyclicNode   `json:"-" validate:"-"`
	Only   *cyclicNode   `json:"only" validate:"omitempty,structonly"`
	hidden *cyclicNode
}

// TestAValueThatContainsItselfIsReported: validating one never ended, and a stack that overflows
// ends the process, which no recover prevents.
func TestAValueThatContainsItselfIsReported(t *testing.T) {
	v := newValidator(t)

	for name, tie := range map[string]func(n *cyclicNode){
		"a pointer":            func(n *cyclicNode) { n.Next = n },
		"two pointers":         func(n *cyclicNode) { n.Next = &cyclicNode{Name: "b", Next: n} },
		"an interface":         func(n *cyclicNode) { n.Any = n },
		"a value in one":       func(n *cyclicNode) { n.Any = cyclicNode{Name: "b", Next: n} },
		"a slice":              func(n *cyclicNode) { n.Children = []*cyclicNode{n} },
		"a map":                func(n *cyclicNode) { n.ByName = map[string]*cyclicNode{"n": n} },
		"a slice of values":    func(n *cyclicNode) { n.Values = make([]cyclicNode, 1); n.Values[0] = *n },
		"a node further along": func(n *cyclicNode) { b := &cyclicNode{Name: "b"}; b.Next = b; n.Next = b },
	} {
		t.Run(name, func(t *testing.T) {
			n := &cyclicNode{Name: "a"}
			tie(n)
			for _, s := range []any{n, *n, &n} {
				if name == "a slice of values" {
					break
				}
				err := v.ValidateStruct(s)
				require.ErrorContains(t, err, "contains itself")
				var validationErrors *error2.ValidationErrors
				assert.NotErrorAs(t, err, &validationErrors, "nothing a client could correct")
			}
		})
	}

	self := cyclicNode{Name: "a", Values: make([]cyclicNode, 1)}
	self.Values[0] = cyclicNode{Name: "b", Values: self.Values}
	assert.ErrorContains(t, v.ValidateStruct(&self), "at Values[0].Values,")
}

// TestAValueMetTwiceIsNotACycle, and neither is one behind a field that is not validated.
func TestAValueMetTwiceIsNotACycle(t *testing.T) {
	v := newValidator(t)

	shared := &cyclicNode{Name: "shared"}
	n := &cyclicNode{Name: "a", Next: shared, Any: shared, Children: []*cyclicNode{shared, shared}}
	n.Parent, n.Only, n.hidden = n, n, n
	n.Plain = []*cyclicNode{n}
	shared.Parent = n
	require.NoError(t, v.ValidateStruct(n))
	assert.NotNil(t, n.hidden)

	shared.Name = ""
	var validationErrors *error2.ValidationErrors
	require.ErrorAs(t, v.ValidateStruct(n), &validationErrors)
	assert.Len(t, *validationErrors, 4, "and it is reported wherever it is met")

	// Every level holds the next one twice. Looked at once per way there, it would never end.
	top := &cyclicNode{Name: "leaf"}
	for range 60 {
		top = &cyclicNode{Name: "level", Plain: []*cyclicNode{top, top}, Next: top}
	}
	require.NoError(t, v.ValidateStruct(top))
}

type rebound struct {
	Name string   `binding:"required"`
	Up   *rebound `binding:"-"`
}

type replaced struct{ Next *replaced }

type ruledFromOutside struct{ Up *ruledFromOutside }

type aliased struct {
	Up *aliased `validate:"shallow"`
}

type holdsReplaced struct{ One replaced }

// TestTheCycleCheckKnowsWhatTheValidatorWasTold: it looked at the validate tag alone, and refused
// values that were validated without trouble.
func TestTheCycleCheckKnowsWhatTheValidatorWasTold(t *testing.T) {
	up := &rebound{Name: "a"}
	up.Up = up
	v := newValidator(t)
	v.SetTagName("binding")
	require.NoError(t, v.ValidateStruct(up))

	r := replaced{}
	r.Next = &r
	v = newValidator(t)
	v.RegisterCustomTypeFunc(func(reflect.Value) any { return "instead" }, replaced{})
	require.NoError(t, v.ValidateStruct(holdsReplaced{One: r}))

	o := &ruledFromOutside{}
	o.Up = o
	v = newValidator(t)
	v.RegisterStructValidationMapRules(map[string]string{"Up": "-"}, ruledFromOutside{})
	require.NoError(t, v.ValidateStruct(o))

	rules := map[string]string{"Up": "-"}
	v = newValidator(t)
	v.RegisterStructValidationMapRules(rules, ruledFromOutside{})
	rules["Up"] = "omitempty"
	require.NoError(t, v.ValidateStruct(o), "the rules are those it was given")

	a := &aliased{}
	a.Up = a
	v = newValidator(t)
	v.RegisterAlias("shallow", "omitempty,structonly")
	require.NoError(t, v.ValidateStruct(a))

	custom := goValidator.New()
	custom.SetTagName("binding")
	require.NoError(t, (&Validator{Validate: custom}).ValidateStruct(up), "one made elsewhere is taken as it is")

	v = newValidator(t)
	v.SetTagName("rules")
	assert.ErrorContains(t, v.ValidateStruct(up), `rules:"-"`)
}

type anyItems struct {
	Items []any `validate:"dive"`
}

type selfMaps struct {
	Levels map[string]any        `validate:"dive,dive"`
	Keyed  map[string]*selfMaps  `validate:"dive,keys,max=5,endkeys,required"`
	Bare   map[string]*selfMaps  `validate:"dive,keys,max=5,endkeys"`
	Far    map[string]**selfMaps `validate:"dive,keys,max=5,endkeys"`
}

func TestCyclesThroughSlicesAndMaps(t *testing.T) {
	v := newValidator(t)

	items := anyItems{Items: make([]any, 1)}
	items.Items[0] = items
	assert.ErrorContains(t, v.ValidateStruct(items), "contains itself, at Items[0].Items,", "through a copy in an interface")

	levels := map[string]any{}
	levels["self"] = levels
	require.NoError(t, v.ValidateStruct(selfMaps{Levels: levels}), "it is looked into twice, and then it ends")

	keyed := &selfMaps{}
	keyed.Keyed = map[string]*selfMaps{"a": keyed}
	assert.ErrorContains(t, v.ValidateStruct(keyed), "Keyed[a]", "behind the rules of the keys")
	bare := &selfMaps{}
	bare.Bare = map[string]*selfMaps{"a": bare}
	assert.ErrorContains(t, v.ValidateStruct(bare), "Bare[a]")

	far := &selfMaps{}
	far.Far = map[string]**selfMaps{"a": &far}
	require.NoError(t, v.ValidateStruct(far), "only a pointer to a struct is followed without a rule")

	var self any
	self = &self
	assert.ErrorContains(t, v.ValidateStruct(struct{ Any any }{self}), "contains itself, at Any,")
}

// TestALongListIsNotACycle: the way to every entry was kept as text, so ten thousand of them took a
// gigabyte.
func TestALongListIsNotACycle(t *testing.T) {
	v := newValidator(t)
	var first *replaced
	for range 10_000 {
		first = &replaced{Next: first}
	}
	require.NoError(t, v.ValidateStruct(first))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	require.NoError(t, v.refuseCycle(first, nil))
	runtime.ReadMemStats(&after)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(20<<20))

	last := first
	for last.Next != nil {
		last = last.Next
	}
	last.Next = first
	assert.Less(t, len(v.ValidateStruct(first).Error()), 400)
}

type plainItem struct {
	Name string
	at   *plainItem //nolint:unused // the test is about it
}

type plainOrder struct {
	Items  []plainItem
	ByName map[string]*plainItem
	Twice  [2]plainItem
}

type list []list

func TestWhichTypesMayContainThemselves(t *testing.T) {
	for _, plain := range []any{1, "a", plainOrder{}, &plainOrder{}, []*plainOrder{}, map[plainItem]plainOrder{}} {
		assert.False(t, mayContainItself(reflect.TypeOf(plain)), "%T", plain)
	}
	for _, recursive := range []any{replaced{}, &replaced{}, []replaced{}, map[string]*replaced{}, list{}, anyItems{},
		struct {
			Order struct{ Last []map[string]aliased }
		}{}} {
		assert.True(t, mayContainItself(reflect.TypeOf(recursive)), "%T", recursive)
		assert.True(t, mayContainItself(reflect.TypeOf(recursive)), "%T, again", recursive)
	}
}
