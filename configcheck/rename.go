package configcheck

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// eachElement marks, in a Rename's paths, every element of a list or every
// entry of a map.
const eachElement = "[]"

// Rename is a setting whose key changed. ApplyRenames uses it to keep files
// written with the old key working.
type Rename struct {
	// From is the path of the old key, with "[]" for every element of a list
	// or entry of a map: "connect.services[].service-type". It may name a
	// whole block, which then moves with everything in it.
	From string
	// To is the path of the new key, which may be in another block. It has
	// the same path as From up to From's last "[]", because a setting can't
	// move out of the list element it is in. Neither may be inside the other,
	// because the new form could then not be told from the old one.
	To string
	// Values gives the new form of each value that changed along with the
	// key. A value it doesn't list is kept.
	Values map[string]string
}

// ApplyRenames returns settings, typically a map[string]any read from a
// configuration file, with each renamed key moved to its new path, ready for
// Decode. settings itself is not changed.
//
// The findings are one for each old key that settings uses, at its own path,
// naming the new one. They are warnings to show, not problems.
//
// Setting both the old key and the new one is a problem, since either could be
// the one that was meant. Every such pair is reported, in an *Error, and the
// returned settings keep the new key's value, so they can still be decoded to
// find other problems. Any other error means a Rename is malformed, which is a
// programming error rather than a configuration problem.
//
// Renames apply in order, so one can move a block and the next rename a key
// inside it, using the block's new path. A key with a null value is not set.
func ApplyRenames(settings map[string]any, renames []Rename) (map[string]any, []Finding, error) {
	parsed := make([]parsedRename, len(renames))
	for i, r := range renames {
		p, err := r.parse()
		if err != nil {
			return nil, nil, err
		}
		parsed[i] = p
	}

	renamed, _ := copySettings(settings).(map[string]any)
	if renamed == nil {
		renamed = map[string]any{}
	}
	warnings, conflicts := NewCollector(), NewCollector()
	for _, r := range parsed {
		r.apply(renamed, "", r.blocks, warnings, conflicts)
	}
	return renamed, warnings.Findings(), conflicts.Err()
}

// parsedRename is a Rename with its paths split into keys.
type parsedRename struct {
	// blocks are the paths of the lists and maps the setting is inside, each
	// relative to an element of the one before it.
	blocks [][]string
	// from and to are relative to an element of the last of blocks.
	from, to []string
	values   map[string]string
}

func (r Rename) parse() (parsedRename, error) {
	from, to := strings.Split(r.From, eachElement), strings.Split(r.To, eachElement)
	last := len(from) - 1
	if len(to)-1 != last || !slices.Equal(from[:last], to[:last]) {
		return parsedRename{}, fmt.Errorf("configcheck: rename of %q to %q moves it out of its list or map", r.From, r.To)
	}

	p := parsedRename{values: r.Values}
	var err error
	for i, path := range from[:last] {
		// Only a path that follows an element starts with a dot, and one
		// that is empty is an element of an element.
		keys, keysErr := splitKeys(path, i > 0)
		if keysErr != nil {
			err = keysErr
		}
		p.blocks = append(p.blocks, keys)
	}
	for _, half := range []struct {
		path string
		keys *[]string
	}{{from[last], &p.from}, {to[last], &p.to}} {
		keys, keysErr := splitKeys(half.path, last > 0)
		if keysErr != nil || len(keys) == 0 {
			err = errMalformedPath
		}
		*half.keys = keys
	}
	if err != nil {
		return parsedRename{}, fmt.Errorf("configcheck: rename of %q to %q: %w", r.From, r.To, err)
	}
	shorter := min(len(p.from), len(p.to))
	if slices.EqualFunc(p.from[:shorter], p.to[:shorter], strings.EqualFold) {
		return parsedRename{}, fmt.Errorf("configcheck: rename of %q to %q: one is the other, or is inside it", r.From, r.To)
	}
	return p, nil
}

var errMalformedPath = fmt.Errorf("a path is keys joined by dots, with %q after a list or map", eachElement)

// splitKeys returns the keys of path, which starts with a dot if it follows
// an element.
func splitKeys(path string, followsElement bool) ([]string, error) {
	if followsElement {
		if path == "" {
			return nil, nil
		}
		rest, ok := strings.CutPrefix(path, ".")
		if !ok {
			return nil, errMalformedPath
		}
		path = rest
	}
	keys := strings.Split(path, ".")
	if slices.Contains(keys, "") || strings.ContainsAny(path, "[]") {
		return nil, errMalformedPath
	}
	return keys, nil
}

// apply renames the setting in value, which is at path, going through the
// lists and maps in blocks to reach it. A part of the path that isn't there,
// or isn't a block, has nothing to rename; Decode reports it if it is wrong.
func (r parsedRename) apply(value any, path string, blocks [][]string, warnings, conflicts *Collector) {
	if len(blocks) == 0 {
		if block, ok := value.(map[string]any); ok {
			r.move(block, path, warnings, conflicts)
		}
		return
	}

	for _, key := range blocks[0] {
		block, ok := value.(map[string]any)
		if !ok {
			return
		}
		name, inner, ok := lookup(block, key)
		if !ok {
			return
		}
		value, path = inner, JoinPath(path, name)
	}
	switch elements := value.(type) {
	case []any:
		for i, element := range elements {
			r.apply(element, path+"["+strconv.Itoa(i)+"]", blocks[1:], warnings, conflicts)
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(elements)) {
			r.apply(elements[key], path+"["+key+"]", blocks[1:], warnings, conflicts)
		}
	}
}

// move renames the setting within block, which is at path.
func (r parsedRename) move(block map[string]any, path string, warnings, conflicts *Collector) {
	old, ok := find(block, r.from)
	if !ok {
		return
	}
	delete(old.block, old.key)
	value := old.value
	if value == nil {
		return
	}

	from, to := JoinPath(path, strings.Join(r.from, ".")), JoinPath(path, strings.Join(r.to, "."))
	if current, isSet := find(block, r.to); isSet && current.value != nil {
		conflicts.Field(from).Errorf("is the old name of %s, which is also set: remove %s", to, from)
		return
	}

	message := "is deprecated, use " + to
	if text, isString := value.(string); isString {
		if changed, isListed := r.values[text]; isListed {
			value = changed
			message += fmt.Sprintf(" with the value %q in place of %q", changed, text)
		}
	}
	warnings.Field(from).Errorf("%s", message)
	set(block, r.to, value)
}

// setting is a value, and the block and key that hold it.
type setting struct {
	block map[string]any
	key   string
	value any
}

// find returns the setting at keys in block, if there is one.
func find(block map[string]any, keys []string) (setting, bool) {
	last := len(keys) - 1
	for _, k := range keys[:last] {
		_, inner, _ := lookup(block, k)
		next, ok := inner.(map[string]any)
		if !ok {
			return setting{}, false
		}
		block = next
	}
	key, value, ok := lookup(block, keys[last])
	return setting{block: block, key: key, value: value}, ok
}

// set puts value at keys in block, making the blocks on the way. A value in
// the way that isn't a block is left for Decode to report.
func set(block map[string]any, keys []string, value any) {
	last := len(keys) - 1
	for _, k := range keys[:last] {
		name, inner, _ := lookup(block, k)
		if inner == nil {
			inner = map[string]any{}
			block[name] = inner
		}
		next, ok := inner.(map[string]any)
		if !ok {
			return
		}
		block = next
	}
	name, _, _ := lookup(block, keys[last])
	block[name] = value
}

// lookup returns the entry of block for key, ignoring case as mapstructure
// does, and the key as block has it. The key is returned as given if block has
// no such entry.
func lookup(block map[string]any, key string) (string, any, bool) {
	if value, ok := block[key]; ok {
		return key, value, true
	}
	for _, name := range slices.Sorted(maps.Keys(block)) {
		if strings.EqualFold(name, key) {
			return name, block[name], true
		}
	}
	return key, nil, false
}

// copySettings returns value with every map and list in it copied. A list of
// maps, which a TOML file decodes to, becomes a list of any.
func copySettings(value any) any {
	switch value := value.(type) {
	case map[string]any:
		copied := make(map[string]any, len(value))
		for k, v := range value {
			copied[k] = copySettings(v)
		}
		return copied
	case []any:
		copied := make([]any, len(value))
		for i, v := range value {
			copied[i] = copySettings(v)
		}
		return copied
	case []map[string]any:
		copied := make([]any, len(value))
		for i, v := range value {
			copied[i] = copySettings(v)
		}
		return copied
	default:
		return value
	}
}
