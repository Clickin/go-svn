//go:build !gosvn_no_ssh

package rasvn

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

type testSSHServer struct {
	addr    string
	hostKey ssh.Signer
	closeFn func()
}

func startTestSSHServer(t *testing.T, allowedUser, allowedPassword string, allowedPubKey ssh.PublicKey) *testSSHServer {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	srvConfig := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if allowedPassword != "" && c.User() == allowedUser && string(pass) == allowedPassword {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("password rejected")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, pubKey ssh.PublicKey) (*ssh.Permissions, error) {
			if allowedPubKey != nil && c.User() == allowedUser && bytes.Equal(pubKey.Marshal(), allowedPubKey.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("pubkey rejected")
		},
	}
	srvConfig.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go serveFakeSvnSSHConn(raw, srvConfig)
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return &testSSHServer{
		addr:    listener.Addr().String(),
		hostKey: hostSigner,
		closeFn: func() { _ = listener.Close() },
	}
}

func serveFakeSvnSSHConn(raw net.Conn, srvConfig *ssh.ServerConfig) {
	defer func() { _ = raw.Close() }()
	sshConn, chans, reqs, err := ssh.NewServerConn(raw, srvConfig)
	if err != nil {
		return
	}
	defer func() { _ = sshConn.Close() }()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, chanReqs, err := newChan.Accept()
		if err != nil {
			return
		}
		go handleFakeSvnSession(ch, chanReqs, sshConn.User())
	}
}

func handleFakeSvnSession(ch ssh.Channel, reqs <-chan *ssh.Request, user string) {
	defer func() { _ = ch.Close() }()
	started := make(chan string, 1)
	go func() {
		for req := range reqs {
			if req.Type == "exec" && len(req.Payload) >= 4 {
				cmd := string(req.Payload[4:])
				if req.WantReply {
					_ = req.Reply(cmd == "svnserve -t", nil)
				}
				if cmd == "svnserve -t" {
					started <- cmd
				}
				return
			}
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		return
	}
	reader := NewReader(ch)
	writer := NewWriter(ch)
	// Step 1: server greeting (2 2 () ( edit-pipeline svndiff1 ))
	_ = writer.write(List(Word("success"), List(Number(2), Number(2), List(), List(Word("edit-pipeline"), Word("svndiff1")))))
	// Client response ( 2 ( edit-pipeline ... ) url client ( ) )
	clientGreeting, err := reader.Decode()
	if err != nil || clientGreeting.Kind != ListKind || len(clientGreeting.List) < 3 {
		return
	}
	repoURL := string(clientGreeting.List[2].String)
	// Step 2: auth request offering EXTERNAL
	_ = writer.write(List(Word("success"), List(List(Word("EXTERNAL")), String([]byte("test-realm")))))
	if _, err := reader.Decode(); err != nil {
		return
	}
	_ = writer.write(List(Word("success"), List()))
	// Step 3: repository info ( uuid url ( ) )
	_ = writer.write(List(Word("success"), List(String([]byte("00000000-0000-0000-0000-000000000001")), String([]byte(repoURL)), List())))
	// Handle get-latest-rev loop until EOF.
	for {
		cmd, err := reader.Decode()
		if err != nil {
			break
		}
		if cmd.Kind == ListKind && len(cmd.List) > 0 && cmd.List[0].Word == "get-latest-rev" {
			_ = writer.write(List(Word("success"), List(List(), String(nil))))
			_ = writer.write(List(Word("success"), List(Number(42))))
		} else if cmd.Kind == ListKind && len(cmd.List) > 0 && cmd.List[0].Word == "reparent" {
			_ = writer.write(List(Word("success"), List(List(), String(nil))))
			_ = writer.write(List(Word("success"), List()))
		}
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	_ = user
}

func writeSSHHome(t *testing.T, serverAddr string, hostKey ssh.PublicKey, clientPriv ed25519.PrivateKey) string {
	t.Helper()
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if hostKey != nil {
		line := knownhosts.Line([]string{serverAddr}, hostKey) + "\n"
		if err := os.WriteFile(filepath.Join(sshDir, "known_hosts"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if clientPriv != nil {
		block, err := ssh.MarshalPrivateKey(clientPriv, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519"), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestPureGoSSHTunnelDefaultWithoutExternalSSH(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	srv := startTestSSHServer(t, "alice", "", sshPub)
	home := writeSSHHome(t, srv.addr, srv.hostKey.PublicKey(), priv)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SVN_SSH", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	// Clear PATH so spawning an external ssh binary is impossible.
	t.Setenv("PATH", "")

	cfg, err := config.Load(filepath.Join(home, ".subversion"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	session, _, err := ra.Open(ctx, fmt.Sprintf("svn+ssh://alice@%s/repo", srv.addr), &ra.Callbacks{Config: cfg})
	if err != nil {
		t.Fatalf("ra.Open pure-Go svn+ssh failed: %v", err)
	}
	defer func() { _ = session.Close() }()

	rev, err := session.LatestRevision(ctx)
	if err != nil || rev != 42 {
		t.Fatalf("LatestRevision = (%d, %v), want (42, nil)", rev, err)
	}
}

func TestPureGoSSHTunnelHostKeyVerificationAndPrompt(t *testing.T) {
	srv := startTestSSHServer(t, "alice", "s3cr3t", nil)
	home := writeSSHHome(t, srv.addr, nil, nil)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SVN_SSH", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("PATH", "")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	urlStr := fmt.Sprintf("svn+ssh://alice@%s/repo", srv.addr)

	// 1. Non-interactive with unknown host key fails closed.
	pw := "s3cr3t"
	nonInteractive := &ra.Callbacks{
		Auth: auth.Baton{DefaultUsername: "alice", DefaultPassword: &pw},
	}
	if _, _, err := ra.Open(ctx, urlStr, nonInteractive); !errors.Is(err, svn.ErrRANotAuthorized) {
		t.Fatalf("unknown host key non-interactive error = %v, want ErrRANotAuthorized", err)
	}

	// 2. Interactive prompt accepts permanently and caches in DiskProvider.
	authDir := filepath.Join(home, "auth")
	prompted := false
	// DefaultPassword: &pw
	interactive := &ra.Callbacks{
		Auth: auth.Baton{
			Providers:       []auth.Provider{auth.NewDiskProvider(authDir)},
			DefaultPassword: &pw,
			Prompt: auth.Prompt{
				SSHServerTrust: func(_ context.Context, realm, keyType, fp, key string, maySave bool) (*auth.Credentials, error) {
					prompted = true
					if !strings.HasPrefix(fp, "SHA256:") || keyType == "" || !maySave {
						t.Errorf("unexpected prompt args: realm=%q type=%q fp=%q maySave=%v", realm, keyType, fp, maySave)
					}
					return &auth.Credentials{Certificate: key, MaySave: true}, nil
				},
			},
		},
	}
	session, _, err := ra.Open(ctx, urlStr, interactive)
	if err != nil || !prompted {
		t.Fatalf("interactive trust failed: prompted=%v err=%v", prompted, err)
	}
	_ = session.Close()

	// 3. Subsequent non-interactive connection succeeds from cached SSHServerTrust.
	cachedOnly := &ra.Callbacks{
		Auth: auth.Baton{
			Providers:       []auth.Provider{auth.NewDiskProvider(authDir)},
			DefaultPassword: &pw,
		},
	}
	session2, _, err := ra.Open(ctx, urlStr, cachedOnly)
	if err != nil {
		t.Fatalf("cached host key connection failed: %v", err)
	}
	_ = session2.Close()

	// 4. Mismatched known_hosts entry MUST fail closed even when prompt tries to accept!
	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongSigner, err := ssh.NewSignerFromKey(wrongPriv)
	if err != nil {
		t.Fatal(err)
	}
	mismatchHome := writeSSHHome(t, srv.addr, wrongSigner.PublicKey(), nil)
	t.Setenv("HOME", mismatchHome)
	t.Setenv("USERPROFILE", mismatchHome)
	mismatchCallbacks := &ra.Callbacks{
		Auth: auth.Baton{
			DefaultPassword: &pw,
			Prompt: auth.Prompt{
				SSHServerTrust: func(_ context.Context, _, _, _, key string, _ bool) (*auth.Credentials, error) {
					t.Error("SSHServerTrust prompt must never be called on known_hosts key mismatch")
					return &auth.Credentials{Certificate: key}, nil
				},
			},
		},
	}
	if _, _, err := ra.Open(ctx, urlStr, mismatchCallbacks); !errors.Is(err, svn.ErrRANotAuthorized) {
		t.Fatalf("known_hosts mismatch error = %v, want ErrRANotAuthorized", err)
	}
}

func TestPureGoSSHBuiltinOverrideIgnoresSVNSSH(t *testing.T) {
	srv := startTestSSHServer(t, "alice", "s3cr3t", nil)
	home := writeSSHHome(t, srv.addr, srv.hostKey.PublicKey(), nil)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SVN_SSH", "/nonexistent/broken-ssh")
	t.Setenv("SSH_AUTH_SOCK", "")

	cfg := config.New()
	cfg.File("config").Set("tunnels", "ssh", "builtin")
	pw := "s3cr3t"
	cb := &ra.Callbacks{
		Config: cfg,
		Auth:   auth.Baton{DefaultPassword: &pw},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session, _, err := ra.Open(ctx, fmt.Sprintf("svn+ssh://alice@%s/repo", srv.addr), cb)
	if err != nil {
		t.Fatalf("builtin override failed: %v", err)
	}
	_ = session.Close()
}

func TestPureGoSSHCancelDuringDial(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tunnel := NewSSHTunnel(SSHTunnelOptions{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return nil, ctx.Err()
		},
		HostKeyCallback: func(_ string, _ net.Addr, _ ssh.PublicKey) error { return nil },
		AuthMethods:     []ssh.AuthMethod{ssh.Password("unused")},
	})
	_, err := tunnel(ctx, "ssh", "alice", 22, "example.invalid")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled dial error = %v, want context.Canceled", err)
	}
	_ = io.EOF
}

func TestSSHHardeningEdgeCases(t *testing.T) {
	ctx := t.Context()

	// Nil provider in baton.Providers must not panic in checkCachedSSHHostKey.
	baton := &auth.Baton{Providers: []auth.Provider{nil}}
	if matched, err := checkCachedSSHHostKey(ctx, "<svn+ssh://host:22>", "ssh-ed25519 AAAA", baton); err != nil || matched {
		t.Fatalf("checkCachedSSHHostKey(nil provider) = (%v, %v), want (false, nil)", matched, err)
	}

	// Oversized and directory identity files are skipped safely.
	dir := t.TempDir()
	bigKey := filepath.Join(dir, "id_oversized")
	if err := os.WriteFile(bigKey, make([]byte, maxSSHIdentityKeyBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if signers := appendIdentitySigner(ctx, nil, bigKey, nil); len(signers) != 0 {
		t.Fatalf("expected oversized key to be skipped, got %d signers", len(signers))
	}
	if signers := appendIdentitySigner(ctx, nil, dir, nil); len(signers) != 0 {
		t.Fatalf("expected directory key path to be skipped, got %d signers", len(signers))
	}

	// Canceled ctx returns unwrapped context.Canceled from normalizeSSHConnectError.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := normalizeSSHConnectError(canceled, errors.New("boom")); !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
		t.Fatalf("normalizeSSHConnectError(canceled) = %v, want unwrapped context.Canceled", err)
	}
}
