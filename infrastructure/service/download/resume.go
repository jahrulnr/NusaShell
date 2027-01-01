package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StatusError is an HTTP answer that is not the file.
type StatusError struct {
	URL        string
	Code       int
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("GET %s: %d %s", e.URL, e.Code, http.StatusText(e.Code))
}

// ErrDiskFull is a download that stopped because the disk is full.
var ErrDiskFull = errors.New("the disk is full")

// Resumable downloads one large file over links that break. What arrived
// stays in the destination, so a later call continues where this one
// stopped.
type Resumable struct {
	Client *http.Client
	// Stall ends a connection that sends nothing for this long; a new one
	// then takes over.
	Stall time.Duration
	// Tries is how many connections in a row may fail without bringing
	// anything new before the download gives up.
	Tries int
	// Wait is the pause before the next try; it doubles each time.
	Wait time.Duration
}

// Fetch brings dst up to want bytes from url. progress gets the bytes on
// disk so far. A server that cannot continue a partial file makes it start
// over.
func (r Resumable) Fetch(ctx context.Context, url, dst string, want int64, progress func(got int64)) error {
	if r.Stall <= 0 {
		r.Stall = 45 * time.Second
	}
	if r.Tries <= 0 {
		r.Tries = 6
	}
	if r.Wait <= 0 {
		r.Wait = time.Second
	}
	failed := 0
	for {
		before := sizeOf(dst)
		err := r.once(ctx, url, dst, want, progress)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrDiskFull) {
			return err
		}
		wait := r.Wait << min(failed, 6)
		if status, ok := errors.AsType[*StatusError](err); ok {
			// Only a busy server is worth asking again.
			if status.Code != http.StatusTooManyRequests && status.Code < 500 {
				return err
			}
			if status.RetryAfter > 0 {
				wait = min(status.RetryAfter, 5*time.Minute)
			}
		}
		if sizeOf(dst) > before {
			failed = 0
		}
		failed++
		if failed >= r.Tries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func sizeOf(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

func (r Resumable) once(ctx context.Context, url, dst string, want int64, progress func(int64)) error {
	have := sizeOf(dst)
	if want > 0 && have > want {
		if err := os.Truncate(dst, 0); err != nil {
			return err
		}
		have = 0
	}
	if want > 0 && have == want {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The watchdog ends a silent connection; every read restarts it.
	watchdog := time.AfterFunc(r.Stall, cancel)
	defer watchdog.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flag := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusOK:
		have = 0
		flag |= os.O_TRUNC
	case http.StatusPartialContent:
		// A server that answers another range than asked would splice the
		// wrong bytes in.
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", have)) {
			if err := os.Truncate(dst, 0); err != nil {
				return err
			}
			return errors.New("the server answered another part of the file")
		}
		flag |= os.O_APPEND
	case http.StatusRequestedRangeNotSatisfiable:
		if err := os.Truncate(dst, 0); err != nil {
			return err
		}
		return errors.New("the partial file did not match the server's")
	default:
		after, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return &StatusError{URL: url, Code: resp.StatusCode, RetryAfter: time.Duration(after) * time.Second}
	}
	if want > 0 && resp.ContentLength >= 0 && have+resp.ContentLength > want {
		return fmt.Errorf("the server's file is larger than expected (%d bytes, not %d)", have+resp.ContentLength, want)
	}
	out, err := os.OpenFile(dst, flag, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			watchdog.Reset(r.Stall)
			if want > 0 && have+int64(n) > want {
				return errors.New("the server sent more than the file's size")
			}
			if _, err := out.Write(buf[:n]); err != nil {
				if diskFull(err) {
					return ErrDiskFull
				}
				return err
			}
			have += int64(n)
			if progress != nil {
				progress(have)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if want > 0 && have != want {
		return fmt.Errorf("the connection closed at %d of %d bytes", have, want)
	}
	return out.Close()
}

// diskFull reports "no space left" on every system: ENOSPC, and Windows'
// ERROR_DISK_FULL and ERROR_HANDLE_DISK_FULL.
func diskFull(err error) bool {
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	errno, ok := errors.AsType[syscall.Errno](err)
	return ok && os.PathSeparator == '\\' && (errno == 112 || errno == 39)
}
