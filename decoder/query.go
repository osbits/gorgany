package decoder

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
)

// maxIndex and maxElements bound the lists a request can ask for. The index is the client's, and
// a list is as long as its highest index says.
const (
	maxIndex    = 999
	maxElements = 10_000
)

// indexedKey is items[0][name], one member of one element of a collection.
var indexedKey = regexp.MustCompile(`(.+)\[(\d+)\]\[(.+)\]`)

// ParseUrlValues turns the values of a query string or a form into text, lists of text, and
// collections: items[0][name]=a&items[1][name]=b is a list of two maps. An index goes up to 999.
func ParseUrlValues(params url.Values) (QueryParams, error) {
	processedParams := QueryParams{}

	type member struct {
		index int
		name  string
		value []string
	}
	collections := make(map[string][]member)
	lengths := make(map[string]int)
	elements := 0
	for key, values := range params {
		parsed := indexedKey.FindStringSubmatch(key)
		if parsed == nil {
			continue
		}
		collection := parsed[1]
		index, err := strconv.Atoi(parsed[2])
		if err != nil || index > maxIndex {
			return nil, fmt.Errorf("query: the index of parameter %q is over %d", key, maxIndex)
		}
		if length := index + 1; length > lengths[collection] {
			if elements += length - lengths[collection]; elements > maxElements {
				return nil, fmt.Errorf("query: collections with more than %d elements in all", maxElements)
			}
			lengths[collection] = length
		}
		collections[collection] = append(collections[collection], member{index, parsed[3], values})
	}

	for key, values := range params {
		if indexedKey.MatchString(key) {
			continue
		}
		if len(values) == 1 && values[0] == "" {
			continue
		}
		if _, ok := collections[key]; ok {
			return nil, fmt.Errorf("query: parameter %q is given as a value, so it cannot also be an indexed collection", key)
		}
		if len(values) == 1 {
			processedParams[key] = values[0]
		} else {
			processedParams[key] = values
		}
	}

	for collection, members := range collections {
		list := make([]map[string]string, lengths[collection])
		for _, member := range members {
			if len(member.value) != 1 {
				return nil, fmt.Errorf("query: parameter %q[%d].%s must be a string, got %T",
					collection, member.index, member.name, member.value)
			}
			if list[member.index] == nil {
				list[member.index] = make(map[string]string)
			}
			if member.value[0] != "" {
				list[member.index][member.name] = member.value[0]
			}
		}
		processedParams[collection] = list
	}

	return processedParams, nil
}

// PlainUrlValues is ParseUrlValues without collections: items[0][name] is the name of a parameter
// like any other.
func PlainUrlValues(params url.Values) QueryParams {
	plain := QueryParams{}
	for key, values := range params {
		switch {
		case len(values) != 1:
			plain[key] = values
		case values[0] != "":
			plain[key] = values[0]
		}
	}
	return plain
}

type QueryParams map[string]any

func (thiz QueryParams) GetString(key string) string {
	if val, ok := thiz[key].(string); ok {
		return val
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
