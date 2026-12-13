package repobackup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/scrypt"
)

// The .nsbak envelope seals a whole backup archive so the file is useless
// without the owner's password. It is a streaming AES-256-GCM construction
// — archives can be hundreds of MB, so the plaintext is sealed in 64 KiB
// chunks rather than buffered whole:
//
//	magic "NSBAK\x00" (6) | scrypt N-log2, r, p (3) | salt (16) |
//	nonce prefix (7) — the 32-byte header, used as GCM AAD —
//	then per chunk: uint32BE sealed length | gcm.Seal output
//
// Each chunk's 12-byte nonce is prefix(7) | counter(4, big-endian) |
// last-chunk flag(1). The flag rides inside the nonce, so the reader
// learns a chunk's position only by trying the tag: flag 0 first, then 1.
// A final chunk with flag 1 is always written — even an empty one — so a
// stream that ends without it is damaged, not merely short. The password
// is never stored or logged; only its scrypt-derived key touches the data.
const envelopeMagic = "NSBAK\x00" // 6 bytes

var envelopeMagicBytes = []byte(envelopeMagic)

const (
	envelopeSaltSize   = 16
	envelopePrefixSize = 7
	envelopeHeaderSize = len(envelopeMagic) + 3 + envelopeSaltSize + envelopePrefixSize // 32

	kdfLogN = 15
	kdfR    = 8
	kdfP    = 1

	sealChunkSize = 64 << 10
	gcmNonceSize  = 12
	gcmTagSize    = 16 // cipher.AEAD.Overhead for GCM
)

// ErrWrongPasswordOrDamaged is the one failure the envelope reports: a
// wrong password and a damaged file are indistinguishable on purpose, and
// neither leaks which check failed.
var ErrWrongPasswordOrDamaged = errors.New("wrong password or damaged file")

// Seal writes src to dst sealed under password. An empty password is a
// caller bug and is refused.
func Seal(dst io.Writer, src io.Reader, password string) error {
	if password == "" {
		return errors.New("backup seal: password is required")
	}
	salt := make([]byte, envelopeSaltSize)
	prefix := make([]byte, envelopePrefixSize)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	if _, err := rand.Read(prefix); err != nil {
		return err
	}
	key, err := scrypt.Key([]byte(password), salt, 1<<kdfLogN, kdfR, kdfP, 32)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	header := make([]byte, 0, envelopeHeaderSize)
	header = append(header, envelopeMagicBytes...)
	header = append(header, kdfLogN, kdfR, kdfP)
	header = append(header, salt...)
	header = append(header, prefix...)
	if _, err := dst.Write(header); err != nil {
		return err
	}

	// One-chunk lookahead: a chunk's last-flag lives in its nonce, so the
	// writer must know whether more plaintext follows before sealing. Two
	// buffers alternate; the pending chunk is sealed only once the next
	// read proves whether it was final.
	bufs := [2][]byte{make([]byte, sealChunkSize), make([]byte, sealChunkSize)}
	i := 0
	n, last, err := fill(src, bufs[0])
	if err != nil {
		return err
	}
	var counter uint32
	for {
		if last {
			return writeChunk(dst, aead, header, prefix, counter, 1, bufs[i][:n])
		}
		j := 1 - i
		n2, last2, err := fill(src, bufs[j])
		if err != nil {
			return err
		}
		if err := writeChunk(dst, aead, header, prefix, counter, 0, bufs[i][:n]); err != nil {
			return err
		}
		counter++
		i, n, last = j, n2, last2
	}
}

// fill reads up to len(buf) plaintext bytes. last reports that the stream
// ends with this chunk — including the empty read that proves a multiple
// of the chunk size had a final chunk coming.
func fill(src io.Reader, buf []byte) (n int, last bool, err error) {
	n, err = io.ReadFull(src, buf)
	switch err {
	case nil:
		return n, false, nil
	case io.ErrUnexpectedEOF:
		return n, true, nil
	case io.EOF:
		return 0, true, nil
	default:
		return n, false, err
	}
}

// writeChunk seals one plaintext chunk and frames it for the reader.
func writeChunk(dst io.Writer, aead cipher.AEAD, header, prefix []byte, counter uint32, flag byte, plain []byte) error {
	nonce := chunkNonce(prefix, counter, flag)
	sealed := aead.Seal(nil, nonce, plain, header)
	var lb [4]byte
	binary.BigEndian.PutUint32(lb[:], uint32(len(sealed)))
	if _, err := dst.Write(lb[:]); err != nil {
		return err
	}
	_, err := dst.Write(sealed)
	return err
}

func chunkNonce(prefix []byte, counter uint32, flag byte) []byte {
	nonce := make([]byte, gcmNonceSize)
	copy(nonce, prefix)
	binary.BigEndian.PutUint32(nonce[envelopePrefixSize:envelopePrefixSize+4], counter)
	nonce[gcmNonceSize-1] = flag
	return nonce
}

// IsSealed reports whether prefix — at least the magic's length — opens
// with the envelope's magic.
func IsSealed(prefix []byte) bool {
	return len(prefix) >= len(envelopeMagic) && bytes.Equal(prefix[:len(envelopeMagic)], envelopeMagicBytes)
}

// Unseal returns a reader of the plaintext. It reads the header and the
// first chunk before returning, so a wrong password or a damaged header
// fails here rather than mid-stream.
func Unseal(src io.Reader, password string) (io.Reader, error) {
	header := make([]byte, envelopeHeaderSize)
	if _, err := io.ReadFull(src, header); err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	if !bytes.Equal(header[:len(envelopeMagic)], envelopeMagicBytes) {
		return nil, ErrWrongPasswordOrDamaged
	}
	key, err := openKey(password, header)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	u := &unsealer{
		src:     src,
		aead:    aead,
		header:  header,
		prefix:  header[len(envelopeMagic)+3+envelopeSaltSize:],
		counter: 0,
	}
	if err := u.next(); err != nil {
		return nil, err
	}
	return u, nil
}

// openKey derives the chunk key from the password and the header's salt
// and KDF parameters. The parameters are bounded before scrypt runs: a
// crafted header must not be able to turn an archive open into a memory
// exhaustion.
func openKey(password string, header []byte) ([]byte, error) {
	nlog2, r, p := header[len(envelopeMagic)], header[len(envelopeMagic)+1], header[len(envelopeMagic)+2]
	if nlog2 == 0 || nlog2 > 24 || r == 0 || p == 0 {
		return nil, ErrWrongPasswordOrDamaged
	}
	// scrypt's working set is about 128·N·r bytes; cap it well under what
	// a backup open should ever need (the writer's own parameters use 32
	// MiB).
	if 128*(uint64(1)<<nlog2)*uint64(r) > 1<<29 {
		return nil, ErrWrongPasswordOrDamaged
	}
	key, err := scrypt.Key([]byte(password), header[len(envelopeMagic)+3:len(envelopeMagic)+3+envelopeSaltSize], int(1)<<int(nlog2), int(r), int(p), 32)
	if err != nil {
		return nil, ErrWrongPasswordOrDamaged
	}
	return key, nil
}

// unsealer is the streaming plaintext reader Unseal returns.
type unsealer struct {
	src     io.Reader
	aead    cipher.AEAD
	header  []byte // AAD: the whole envelope header
	prefix  []byte // the nonce prefix from the header
	counter uint32
	buf     []byte // plaintext of the current chunk, not yet read
	done    bool   // the flag-1 chunk arrived
}

// next reads and authenticates one chunk into u.buf.
func (u *unsealer) next() error {
	var lb [4]byte
	if _, err := io.ReadFull(u.src, lb[:]); err != nil {
		// The stream ended before its flag-1 chunk: truncated.
		return ErrWrongPasswordOrDamaged
	}
	sealedLen := binary.BigEndian.Uint32(lb[:])
	if sealedLen < gcmTagSize || sealedLen > sealChunkSize+gcmTagSize {
		return ErrWrongPasswordOrDamaged
	}
	sealed := make([]byte, sealedLen)
	if _, err := io.ReadFull(u.src, sealed); err != nil {
		return ErrWrongPasswordOrDamaged
	}
	plain, err := u.open(u.counter, 0, sealed)
	flag := byte(0)
	if err != nil {
		plain, err = u.open(u.counter, 1, sealed)
		flag = 1
		if err != nil {
			return ErrWrongPasswordOrDamaged
		}
	}
	u.counter++
	u.buf = plain
	if flag == 1 {
		u.done = true
	}
	return nil
}

func (u *unsealer) open(counter uint32, flag byte, sealed []byte) ([]byte, error) {
	return u.aead.Open(nil, chunkNonce(u.prefix, counter, flag), sealed, u.header)
}

// Read drains the plaintext. Once the flag-1 chunk is consumed it returns
// io.EOF; anything the source holds after that final chunk is ignored —
// every byte that mattered was already authenticated.
func (u *unsealer) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(u.buf) == 0 {
		if u.done {
			return 0, io.EOF
		}
		if err := u.next(); err != nil {
			return 0, err
		}
	}
	n := copy(p, u.buf)
	u.buf = u.buf[n:]
	return n, nil
}
