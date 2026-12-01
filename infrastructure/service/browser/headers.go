package browser

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/chromedp/cdproto/fetch"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// headerRule is a profile's standing header change with its URL matcher
// compiled. A nil matcher matches every URL.
type headerRule struct {
	re *regexp.Regexp
	op valueobject.BrowserHeaderOp
}

// compileHeaderRules compiles the enabled rules of a profile, in order.
func compileHeaderRules(rules []valueobject.BrowserHeaderRule) ([]headerRule, error) {
	var out []headerRule
	for _, r := range rules {
		if r.Disabled {
			continue
		}
		hr := headerRule{op: r.BrowserHeaderOp}
		if r.Pattern != "" {
			re, err := valueobject.GlobURL(r.Pattern, false)
			if err != nil {
				return nil, fmt.Errorf("header rule %s: %w", r.Name, err)
			}
			hr.re = re
		}
		out = append(out, hr)
	}
	return out, nil
}

// headerOpsFor returns the rules' ops that apply to rawURL at one stage, in
// rule order.
func headerOpsFor(rules []headerRule, rawURL string, response bool) []valueobject.BrowserHeaderOp {
	var out []valueobject.BrowserHeaderOp
	for _, r := range rules {
		if r.op.Response != response || (r.re != nil && !r.re.MatchString(rawURL)) {
			continue
		}
		out = append(out, r.op)
	}
	return out
}

// applyRequestHeaders returns the request headers after ops, keyed by the
// name as it was sent. Names match case-insensitively: set replaces every
// variant, add appends to an existing header (Cookie joins with "; ", the
// rest with ", ") or creates it, remove drops every variant.
func applyRequestHeaders(h map[string]string, ops []valueobject.BrowserHeaderOp) map[string]string {
	out := make(map[string]string, len(h)+len(ops))
	for k, v := range h {
		out[k] = v
	}
	for _, op := range ops {
		key, found := "", false
		for k := range out {
			if strings.EqualFold(k, op.Name) {
				key, found = k, true
				break
			}
		}
		switch op.Op {
		case "set":
			removeRequestHeader(out, op.Name)
			out[op.Name] = op.Value
		case "add":
			if !found {
				out[op.Name] = op.Value
				break
			}
			sep := ", "
			if strings.EqualFold(op.Name, "Cookie") {
				sep = "; "
			}
			out[key] = out[key] + sep + op.Value
		case "remove":
			removeRequestHeader(out, op.Name)
		}
	}
	return out
}

func removeRequestHeader(h map[string]string, name string) {
	for k := range h {
		if strings.EqualFold(k, name) {
			delete(h, k)
		}
	}
}

// requestHeaderEntries lists headers as CDP entries, sorted by name so the
// same set always produces the same request.
func requestHeaderEntries(h map[string]string) []*fetch.HeaderEntry {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]*fetch.HeaderEntry, 0, len(names))
	for _, k := range names {
		out = append(out, &fetch.HeaderEntry{Name: k, Value: h[k]})
	}
	return out
}

// applyResponseHeaders returns the response header entries after ops. Entries
// keep their order: set drops every entry of the name and appends one, add
// appends, remove drops every entry of the name.
func applyResponseHeaders(entries []*fetch.HeaderEntry, ops []valueobject.BrowserHeaderOp) []*fetch.HeaderEntry {
	out := append([]*fetch.HeaderEntry(nil), entries...)
	for _, op := range ops {
		if op.Op == "add" {
			out = append(out, &fetch.HeaderEntry{Name: op.Name, Value: op.Value})
			continue
		}
		kept := out[:0]
		for _, e := range out {
			if !strings.EqualFold(e.Name, op.Name) {
				kept = append(kept, e)
			}
		}
		out = kept
		if op.Op == "set" {
			out = append(out, &fetch.HeaderEntry{Name: op.Name, Value: op.Value})
		}
	}
	return out
}
