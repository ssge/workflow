package application

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// Repair is a validated EditVariables or RetryIncident payload.
type Repair struct {
	ExpectedRevision int64
	Set              map[string]any
	Unset            []string
}

// ParseRepair validates a repair payload already decoded by
// evaluator.ParseVariables (strict JSON, decimal profile, normalized
// numbers), so that every transport and the engine admit the same commands.
func ParseRepair(kind CommandKind, payload map[string]any) (Repair, error) {
	fields := map[string]bool{"expectedRevision": true}
	switch kind {
	case EditVariables:
		fields["set"], fields["unset"] = true, true
	case RetryIncident:
	default:
		return Repair{}, fmt.Errorf("%s is not a repair command", kind)
	}
	if len(payload) != len(fields) {
		return Repair{}, fmt.Errorf("%s requires exactly the fields %v", kind, keys(fields))
	}
	for name := range payload {
		if !fields[name] {
			return Repair{}, fmt.Errorf("unknown %s field %q", kind, name)
		}
	}
	number, ok := payload["expectedRevision"].(json.Number)
	revision, err := strconv.ParseInt(string(number), 10, 64)
	if !ok || err != nil || revision < 1 {
		return Repair{}, errors.New("expectedRevision must be a positive integer")
	}
	out := Repair{ExpectedRevision: revision}
	if kind == RetryIncident {
		return out, nil
	}
	set, ok := payload["set"].(map[string]any)
	if !ok {
		return Repair{}, errors.New("set must be an object")
	}
	unset, ok := payload["unset"].([]any)
	if !ok {
		return Repair{}, errors.New("unset must be an array of names")
	}
	if len(set) == 0 && len(unset) == 0 {
		return Repair{}, errors.New("variable patch is empty")
	}
	seen := make(map[string]bool, len(unset))
	for _, raw := range unset {
		name, ok := raw.(string)
		if !ok {
			return Repair{}, errors.New("unset must be an array of names")
		}
		if seen[name] {
			return Repair{}, fmt.Errorf("duplicate unset name %q", name)
		}
		if _, overlap := set[name]; overlap {
			return Repair{}, fmt.Errorf("variable %q is both set and unset", name)
		}
		seen[name] = true
		out.Unset = append(out.Unset, name)
	}
	out.Set = set
	return out, nil
}

func keys(fields map[string]bool) []string {
	out := make([]string, 0, len(fields))
	for _, name := range []string{"expectedRevision", "set", "unset"} {
		if fields[name] {
			out = append(out, name)
		}
	}
	return out
}
