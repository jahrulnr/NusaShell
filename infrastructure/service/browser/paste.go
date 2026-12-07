package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chromedp/cdproto/dom"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// pasteEventJS receives the files as one JSON argument. Their bytes arrive
// base64-encoded because that is JSON's bytes shape; rebuilding File objects
// here keeps the payload out of the evaluated source.
const pasteEventJS = `function(files) {
	const target = document.activeElement || document.body || document.documentElement;
	if (!target) throw new Error("the page has nowhere to paste");
	const dt = new DataTransfer();
	for (const f of files || []) {
		const bin = atob(f.data || "");
		const bytes = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
		dt.items.add(new File([bytes], f.name || "paste", { type: f.mime || "application/octet-stream" }));
	}
	let ev;
	try {
		ev = new ClipboardEvent("paste", { clipboardData: dt, bubbles: true, cancelable: true });
	} catch {
		ev = new Event("paste", { bubbles: true, cancelable: true });
	}
	if (!ev.clipboardData || ev.clipboardData.files.length !== dt.files.length) {
		Object.defineProperty(ev, "clipboardData", { value: dt });
	}
	target.dispatchEvent(ev);
	return dt.files.length;
}`

// PasteFiles pastes files into the focused file input when there is one;
// otherwise it dispatches the paste event web apps read. Files bound to an
// input need real paths, so they live in a private temporary directory until
// the tab closes.
func (s *Session) PasteFiles(ctx context.Context, files []dservice.PastedFile) error {
	if len(files) == 0 {
		return nil
	}
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	active, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{
		Expression: `(document.activeElement && document.activeElement.matches && document.activeElement.matches('input[type="file"]')) ? document.activeElement : null`})
	if err != nil {
		return s.fail(err)
	}
	if active.Result != nil && active.Result.ObjectID != "" {
		objectID := active.Result.ObjectID
		defer func() {
			_, _ = chromedp.Call(c, cdpruntime.ReleaseObject, cdpruntime.ReleaseObjectParams{ObjectID: objectID})
		}()
		paths, err := s.writePasteFiles(files)
		if err != nil {
			return err
		}
		if _, err := chromedp.Call(c, dom.SetFileInputFiles, dom.SetFileInputFilesParams{Files: paths, ObjectID: objectID}); err != nil {
			return s.fail(err)
		}
		// Current Chromium fires the input/change pair itself here; adding
		// another pair would double the page's handlers.
		return nil
	}

	doc, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: "document"})
	if err != nil {
		return s.fail(err)
	}
	if doc.Result == nil || doc.Result.ObjectID == "" {
		return errors.New("the page has no document")
	}
	defer func() {
		_, _ = chromedp.Call(c, cdpruntime.ReleaseObject, cdpruntime.ReleaseObjectParams{ObjectID: doc.Result.ObjectID})
	}()
	raw, _ := json.Marshal(files)
	res, err := chromedp.Call(c, cdpruntime.CallFunctionOn, cdpruntime.CallFunctionOnParams{
		ObjectID: doc.Result.ObjectID, FunctionDeclaration: pasteEventJS,
		Arguments: []*cdpruntime.CallArgument{{Value: raw}}, ReturnByValue: new(true)})
	if err != nil {
		return s.fail(err)
	}
	if res.ExceptionDetails != nil {
		desc := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			desc = res.ExceptionDetails.Exception.Description
		}
		return fmt.Errorf("paste failed: %s", desc)
	}
	return nil
}

// writePasteFiles keeps one private directory per tab: file inputs reference
// paths, and removing them while the page may upload them would break the
// paste. close removes the directory.
func (s *Session) writePasteFiles(files []dservice.PastedFile) ([]string, error) {
	s.pasteMu.Lock()
	defer s.pasteMu.Unlock()
	if s.pasteDir == "" {
		dir, err := os.MkdirTemp("", "nusashell-paste-*")
		if err != nil {
			return nil, err
		}
		s.pasteDir = dir
	}
	paths := make([]string, 0, len(files))
	for i, f := range files {
		name := filepath.Base(strings.TrimSpace(f.Name))
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = "paste"
		}
		dir := filepath.Join(s.pasteDir, fmt.Sprintf("%02d", i+1))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, f.Data, 0o600); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}
