package docker

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// dialers connect a command's stdin and stdout to a port inside. The first
// one the image has is used; bash needs nothing installed. A server that
// listens on ::1 alone is found in the container's table of sockets.
const dialers = `p=%d; h=127.0.0.1
grep -qi ' [0-9A-F]*:%04X [0-9A-F:]* 0A ' /proc/net/tcp 2>/dev/null ||
  { grep -qi ' 00000000000000000000000001000000:%04X [0-9A-F:]* 0A ' /proc/net/tcp6 2>/dev/null && h=::1; }
if command -v socat >/dev/null 2>&1; then case $h in ::1) h='[::1]';; esac; exec socat - "TCP:$h:$p"; fi
if command -v nc >/dev/null 2>&1; then exec nc "$h" "$p"; fi
if command -v bash >/dev/null 2>&1; then exec bash -c 'exec 3<>"/dev/tcp/$0/$1" || exit 1; cat <&0 >&3 & cat <&3; kill $! 2>/dev/null; exit 0' "$h" "$p"; fi
if command -v python3 >/dev/null 2>&1; then exec python3 -c '
import os,socket,sys,threading
s=socket.create_connection((sys.argv[1],int(sys.argv[2])))
def up():
    while True:
        b=os.read(0,65536)
        if not b: break
        s.sendall(b)
    s.shutdown(socket.SHUT_WR)
threading.Thread(target=up,daemon=True).start()
while True:
    b=s.recv(65536)
    if not b: break
    os.write(1,b)
' "$h" "$p"; fi
if command -v node >/dev/null 2>&1; then exec node -e 'const s=require("net").connect(+process.argv[2],process.argv[1]);process.stdin.pipe(s);s.pipe(process.stdout);s.on("error",()=>process.exit(1))' "$h" "$p"; fi
echo "the container has no socat, nc, bash, python3, or node to reach a port with" >&2
exit 127`

// portConn is a connection to a port inside a container, carried by a small
// command there.
type portConn struct {
	*stream
	errs *tail
}

// Dial connects to a port inside the container. Publishing a port needs a
// new container, and its address is out of reach where Docker runs in a
// virtual machine, so the bytes go through a command instead.
func (e *Engine) Dial(ctx context.Context, rec aggregate.DockerContainer, port int) (io.ReadWriteCloser, error) {
	box, err := e.Box(ctx, rec, nil)
	if err != nil {
		return nil, err
	}
	errs := &tail{}
	s, err := box.exec(ctx, execConfig{AttachStdin: true, Cmd: []string{"/bin/sh", "-c", fmt.Sprintf(dialers, port, port, port)}}, errs)
	if err != nil {
		return nil, err
	}
	return &portConn{s, errs}, nil
}

func (p *portConn) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n == 0 && errors.Is(err, io.EOF) {
		if exit := p.ended(); exit.Code == 127 {
			return 0, errors.New(p.errs.String())
		}
	}
	return n, err
}

func (p *portConn) Write(b []byte) (int, error) { return p.conn.Write(b) }
func (p *portConn) CloseWrite() error           { return p.conn.CloseWrite() }
func (p *portConn) Close() error                { return p.conn.Close() }
