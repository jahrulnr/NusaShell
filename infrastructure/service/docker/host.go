package docker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Dockers on other computers: a saved host is reached through an SSH machine
// of NusaShell's own, or at an address, with or without certificates.

// Hosts is what the engine asks about saved hosts.
type Hosts interface {
	// Endpoint answers a saved host by its endpoint id.
	Endpoint(ctx context.Context, id string) (dservice.DockerEndpoint, error)
	// Dial opens a connection to the Docker on an SSH machine.
	Dial(ctx context.Context, machineID, socket string) (net.Conn, error)
}

// UseHosts sets where saved hosts come from. It is called once, before the
// engine is asked anything.
func (e *Engine) UseHosts(h Hosts) { e.hosts = h }

func isHost(id string) bool { return strings.HasPrefix(id, aggregate.DockerHostPrefix) }

// certFlags are the docker command's flags for a folder of certificates. A
// server that asks for none of its clients needs the ca.pem alone.
func certFlags(dir string) ([]string, error) {
	ca := filepath.Join(dir, "ca.pem")
	if _, err := os.Stat(ca); err != nil {
		return nil, unavailable(fmt.Errorf("the folder with its certificates has no ca.pem that can be read: %w", err))
	}
	flags := []string{"--tlsverify", "--tlscacert", ca}
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := os.Stat(cert); err == nil {
		flags = append(flags, "--tlscert", cert, "--tlskey", key)
	}
	return flags, nil
}

// onThisComputer reports an address that leads back here, whatever name it
// goes by. Containers there can reach what listens on our loopback.
func onThisComputer(host string) bool {
	if host == "" || strings.HasPrefix(host, "unix://") || strings.HasPrefix(host, "npipe://") {
		return true
	}
	u, err := url.Parse(host)
	if err != nil {
		return false
	}
	name := u.Hostname()
	if mine, err := os.Hostname(); err == nil && strings.EqualFold(name, mine) {
		return true
	}
	ips := []net.IP{net.ParseIP(name)}
	if ips[0] == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		ips, _ = net.DefaultResolver.LookupIP(ctx, "ip", name)
	}
	own, _ := net.InterfaceAddrs()
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return true
		}
		for _, a := range own {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// relay lets the docker command reach a Docker behind an SSH machine: it
// knows neither that connection nor its password. It listens on loopback
// with certificates made for this one command, so no other program here can
// use it.
type relay struct {
	endpoint dservice.DockerEndpoint
	ln       net.Listener
}

func (c *client) relay() (*relay, error) {
	dir, err := os.MkdirTemp("", "nusashell-docker-")
	if err != nil {
		return nil, err
	}
	config, err := relayCertificates(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", config)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	r := &relay{ln: ln, endpoint: dservice.DockerEndpoint{ID: "relay", Host: "tcp://" + ln.Addr().String(), Certs: dir}}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.carry(conn.(*tls.Conn))
		}
	}()
	return r, nil
}

func (r *relay) close() {
	_ = r.ln.Close()
	_ = os.RemoveAll(r.endpoint.Certs)
}

func (c *client) carry(near *tls.Conn) {
	defer near.Close()
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	if near.HandshakeContext(ctx) != nil {
		return
	}
	far, err := c.dial(ctx)
	if err != nil {
		// The command shows an answer's text, not why a connection closed.
		msg := err.Error()
		_, _ = fmt.Fprintf(near, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(msg), msg)
		return
	}
	defer far.Close()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(far, near)
		_ = far.CloseWrite()
	})
	_, _ = io.Copy(near, far)
	_ = near.Close()
	wg.Wait()
}

// relayCertificates makes one key pair that is its own authority, for both
// ends, and leaves it in dir the way the docker command reads it.
func relayCertificates(dir string) (*tls.Config, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "nusashell"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IsCA:        true, BasicConstraintsValid: true, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
	if err != nil {
		return nil, err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
	for name, data := range map[string][]byte{"ca.pem": certPEM, "cert.pem": certPEM, "key.pem": keyPEM} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return nil, err
		}
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}, err
}

var errNoHosts = errors.New("this Docker host no longer exists")
