package decoder

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// maxIndex and maxElements bound the lists a request can ask for. The index is the client's, and
// a list is as long as its highest index says.
const (
	maxIndex    = 999
	maxElements = 10_000
)

// indexedKey is items[0][name], one member of one element of a collection.
var indexedKey = regexp.MustCompile(`(.+)\[(\d+)\]\[(.+)\]`)

// collection is what a request says of one list.
type collection struct {
	members []member
	length  int
	err     error // why it cannot be read
}

type member struct {
	key   string
	index int
	name  string
}

// collectionsOf returns the collections in params by their names, and those names in order.
func collectionsOf(params url.Values) (map[string]*collection, []string) {
	collections := map[string]*collection{}
	for _, key := range slices.Sorted(maps.Keys(params)) {
		parsed := indexedKey.FindStringSubmatch(key)
		if parsed == nil {
			continue
		}
		list := collections[parsed[1]]
		if list == nil {
			list = &collection{}
			collections[parsed[1]] = list
		}
		index, err := strconv.Atoi(parsed[2])
		switch {
		case list.err != nil:
		case err != nil || index > maxIndex:
			list.err = fmt.Errorf("query: the index of parameter %q is over %d", key, maxIndex)
		case len(params[key]) != 1:
			list.err = fmt.Errorf("query: parameter %q must be a string, got %T", key, params[key])
		}
		list.members = append(list.members, member{key, index, parsed[3]})
		list.length = max(list.length, index+1)
	}

	names := slices.Sorted(maps.Keys(collections))
	elements := 0
	for _, name := range names {
		list := collections[name]
		if value, given := params[name]; list.err == nil && given && (len(value) != 1 || value[0] != "") {
			list.err = fmt.Errorf("query: parameter %q is given as a value, so it cannot also be an indexed collection", name)
		}
		if list.err != nil {
			continue
		}
		if elements+list.length > maxElements {
			list.err = fmt.Errorf("query: collections with more than %d elements in all", maxElements)
			continue
		}
		elements += list.length
	}
	return collections, names
}

// ParseUrlValues turns the values of a query string or a form into text, lists of text, and
// collections: items[0][name]=a&items[1][name]=b is a list of two maps. An index goes up to 999.
func ParseUrlValues(params url.Values) (QueryParams, error) {
	collections, names := collectionsOf(params)
	for _, name := range names {
		if err := collections[name].err; err != nil {
			return nil, err
		}
	}
	return paramsOf(params, collections), nil
}

// ReadableUrlValues is ParseUrlValues for a caller that cannot refuse a request. A collection that
// cannot be read does not take the other parameters along: each of its members is there under its
// whole name, prices[10452][amount], instead.
func ReadableUrlValues(params url.Values) QueryParams {
	collections, _ := collectionsOf(params)
	return paramsOf(params, collections)
}

func paramsOf(params url.Values, collections map[string]*collection) QueryParams {
	processed := QueryParams{}
	plain := func(key string) {
		switch values := params[key]; {
		case len(values) != 1:
			processed[key] = values
		case values[0] != "":
			processed[key] = values[0]
		}
	}
	for key := range params {
		if !indexedKey.MatchString(key) {
			plain(key)
		}
	}
	for name, collection := range collections {
		if collection.err != nil {
			for _, member := range collection.members {
				plain(member.key)
			}
			continue
		}
		list := make([]map[string]string, collection.length)
		for _, member := range collection.members {
			if list[member.index] == nil {
				list[member.index] = make(map[string]string)
			}
			if value := params[member.key][0]; value != "" {
				list[member.index][member.name] = value
			}
		}
		processed[name] = list
	}
	return processed
}

type QueryParams map[string]any

// GetString returns the text of a parameter. One member of a collection, items[0][name], is found
// under its whole name too.
func (thiz QueryParams) GetString(key string) string {
	if val, ok := thiz[key].(string); ok {
		return val
	}
	if strings.HasSuffix(key, "]") {
		if parsed := indexedKey.FindStringSubmatch(key); parsed != nil {
			list := thiz.GetArrayMap(parsed[1])
			if index, err := strconv.Atoi(parsed[2]); err == nil && index < len(list) {
				return list[index][parsed[3]]
			}
		}
	}
	return ""
}

func (thiz QueryParams) GetArray(key string) []string {
	if val, ok := thiz[key].([]string); ok {
		return val
	}
	return []string{}
}

func (thiz QueryParams) GetArrayMap(key string) []map[string]string {
	if val, ok := thiz[key].([]map[string]string); ok {
		return val
	}
	return []map[string]string{}
}

func (thiz QueryParams) AsMap() map[string]any {
	return thiz
}
