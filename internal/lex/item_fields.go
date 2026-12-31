package lex

import (
	"bytes"
	"slices"
	"strings"
)

// withFields returns a fragment with new values of header fields. An empty value clears a field, and the fields not
// named stay.
func withFields(raw []byte, fields []ItemField) ([]byte, error) {
	header := fragmentHeader(raw)
	if len(header) == 0 {
		return nil, subRefuse("the fragment has no header to hold fields")
	}
	lines := bytes.SplitAfter(header, []byte("\n"))
	lines = slices.DeleteFunc(lines, func(line []byte) bool { return len(line) == 0 })
	for _, field := range fields {
		value := strings.TrimSpace(field.Value)
		if strings.ContainsAny(field.Value, "\r\n") {
			return nil, subRefuse("the value of %s must be one line", field.Name)
		}
		if field.Name == "вид" && value != "" && !slices.Contains(fragmentKinds, value) {
			return nil, subRefuse("вид is one of %s, got %q", strings.Join(fragmentKinds, ", "), value)
		}
		line := []byte(field.Name + ": " + value + "\n")
		at := slices.IndexFunc(lines, func(line []byte) bool { return bytes.HasPrefix(line, []byte(field.Name+":")) })
		switch {
		case field.Name == "вид" && value == "":
			lines = slices.DeleteFunc(lines, func(line []byte) bool { return bytes.HasPrefix(line, []byte("вид:")) })
		case at >= 0:
			lines[at] = line
		default:
			lines = slices.Insert(lines, len(lines)-1, line) // before the closing line
		}
	}
	return slices.Concat(bytes.Join(lines, nil), raw[len(header):]), nil
}
