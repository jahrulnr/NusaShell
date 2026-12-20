// Package download streams one HTTP asset to a file with running byte
// counts — the shared fetch half of the pinned-binary installers
// (offline speech, computer use).
package download

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
)

// ToFile streams url into dst, reporting running byte counts through
// progress (may be nil). The caller owns cleanup; ctx cancellation
// aborts the transfer.
func ToFile(ctx context.Context, client *http.Client, url, dst string, progress func(got, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	var total int64 = -1
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	buf := make([]byte, 256<<10)
	var got int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				out.Close()
				return err
			}
			got += int64(n)
			if progress != nil {
				progress(got, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	return out.Close()
}
