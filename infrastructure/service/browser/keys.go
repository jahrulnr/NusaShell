package browser

import (
	"fmt"

	"github.com/chromedp/chromedp/kb"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// domKeyRunes maps a DOM key name back to the rune kb.Encode expects:
// single characters pass through, named keys resolve through the table.
var domKeyRunes = func() map[string]rune {
	m := map[string]rune{}
	for r, k := range kb.Keys {
		if _, ok := m[k.Key]; !ok {
			m[k.Key] = r
		}
	}
	return m
}()

// keyRune resolves a DOM key name to its rune — the one rule Session.Key
// and KeyEvents share.
func keyRune(name string) (rune, error) {
	if rs := []rune(name); len(rs) == 1 {
		return rs[0], nil
	}
	if r, ok := domKeyRunes[name]; ok {
		return r, nil
	}
	return 0, fmt.Errorf("unknown key %q", name)
}

// KeyEvents is the DOM-name → event sequence both keyboard paths share:
// the same kb.Encode run Session.Key dispatches over CDP, translated
// field for field into the native bridge's key_event arguments, with the
// modifier mask applied the same way.
func KeyEvents(name string, modifiers int) ([]dservice.NativeKeyEvent, error) {
	r, err := keyRune(name)
	if err != nil {
		return nil, err
	}
	var out []dservice.NativeKeyEvent
	for _, p := range kb.Encode(r) {
		p.Modifiers |= int64(modifiers)
		out = append(out, dservice.NativeKeyEvent{
			Type:                  string(p.Type),
			Key:                   p.Key,
			Code:                  p.Code,
			Text:                  p.Text,
			WindowsVirtualKeyCode: int(p.WindowsVirtualKeyCode),
			Modifiers:             int(p.Modifiers),
		})
	}
	return out, nil
}
