# Design: Enterprise Authentication and Authorization

Status: proposed. Supersedes `docs/design-kerberos-mtls.md`, the
`NTLM/Negotiate (Kerberos)` and `SASL mechanisms other than …` non-goals in
[DESIGN.md](../DESIGN.md) §1.2, and the AD/OAuth non-goal in
[design-server.md](./design-server.md) §1.2 once accepted.

This document specifies end-to-end authentication and directory-backed
authorization across both the `go-svn` **client** (`gosvn`, `ra/radav`,
`ra/rasvn`) and **servers** (`gosvn-httpd` / `server/dav`, `gosvnserve` /
`server/svnproto`, `server/authz`), while keeping `CGO_ENABLED=0` mandatory on
Linux, macOS, and Windows (`amd64` and `arm64`):

1. **Kerberos, GSSAPI, SPNEGO, Windows SSPI, and PKINIT** — powered by
   `github.com/otuschhoff/gokrb5/v9` (pure Go, Go 1.26+) and
   `github.com/otuschhoff/gokrb5/v9/gssapi/sspi` on Windows, covering HTTP
   `Negotiate` (RFC 4559 / RFC 4178) over `http(s)://` and SASL `GSSAPI`
   (RFC 4752 / RFC 4121) over `svn://` for both initiators and acceptors.
2. **Client-side TLS certificates (mTLS)** — PEM and modern/legacy PKCS#12
   identities for `https://` and PKINIT, compatible with Apache Subversion's
   `servers` configuration and `~/.subversion/auth` cache.
3. **Active Directory server backend (`adbind/ad` + `adbind/pki`)** — optional
   integration with `github.com/otuschhoff/adbind/ad` and
   `github.com/otuschhoff/adbind/pki` providing multi-SPN keytab service
   authentication, PAC and LDAP `tokenGroups` / `1.2.840.113556.1.4.1941`
   nested group resolution inside Subversion `authz` files (repository-wide and
   subpath rules), automatic AD CS server TLS certificate (re-)enrollment, CRL
   revocation checking for mTLS clients, and KB5014754-compliant mTLS-to-AD
   principal mapping.
4. **Cloud and federated identity (`opkssh` and Microsoft Entra ID)** —
   assessment and concrete integration architecture for keyless OIDC SSH via
   [openpubkey/opkssh](https://github.com/openpubkey/opkssh) on `svn+ssh://`
   and OAuth 2.0 / OIDC (Microsoft Entra ID) login on `https://` for both
   `gosvn` and stock Subversion clients.

---

## 1. Goals and non-goals

### 1.1 Goals

* **Full client Kerberos/GSSAPI parity and beyond (`gosvn`, `ra`).**
  Authenticate to `mod_dav_svn` (`mod_auth_gssapi` / IIS `Negotiate`),
  `svnserve --sasl` (`GSSAPI`), `gosvn-httpd`, and `gosvnserve` using **every**
  credential acquisition method supported by `gokrb5/v9` and `adbind/ad`:
  * **Credential caches (`ccache`)**: `FILE:`, `DIR:`, `MEMORY:`, `KCM:`
    (macOS native Kerberos Cache Manager and Linux `sssd-kcm` over Unix domain
    sockets), and `KEYRING:` (Linux kernel keyring), plus optional `FILE:`
    service-ticket write-back on Linux.
  * **Windows SSPI (`sspi`)**: native Win32 `secur32.dll` syscall integration
    via `gokrb5/v9/gssapi/sspi` (`CGO_ENABLED=0`) using either the current
    logged-on Windows user (LSA / CloudAP / Windows Hello / smartcard SSO) or
    explicit domain credentials.
  * **Keytabs (`keytab`)**: `KRB5_CLIENT_KTNAME` or explicit path, principal
    selection, file-replacement detection, and lazy on-demand TGT renewal.
  * **Password prompt (`password`)**: interactive `Prompt.Simple` or
    `--password-from-stdin` performing a Kerberos AS exchange (`PA-ENC-TIMESTAMP`
    and `PA-FX-FAST`), never persisted to `~/.subversion/auth`.
  * **PKINIT (`pkinit`)**: RFC 4556 X.509 client certificate and key (PEM,
    PKCS#12, or external `crypto.Signer`) acquiring a TGT directly from the KDC
    with configurable KDC certificate trust.
* **Client mTLS parity.** Present client certificates when an `https://` server
  requests one, honouring `ssl-client-cert-file`, `ssl-client-cert-password`,
  `store-ssl-client-cert-pp*`, C Subversion's `svn.ssl.client-passphrase` disk
  cache, and optional `svn.ssl.client-cert` prompt caching.
* **Two-tier server Kerberos/GSSAPI architecture (`gosvn-httpd`, `gosvnserve`).**
  * **Standalone Kerberos tier**: requires only `gokrb5/v9` and a service
    keytab (`HTTP/<fqdn>`, `svn/<fqdn>`, load-balancer VIPs, and DNS aliases) —
    works with MIT krb5, Heimdal, FreeIPA, Samba, and Active Directory without
    LDAP connectivity.
  * **Active Directory tier**: uses `github.com/otuschhoff/adbind/ad` (site-aware
    DNS SRV topology discovery, controller-pinned LDAPS/GSSAPI sessions, PAC +
    directory group queries, `adtls` mTLS verification) and optionally
    `github.com/otuschhoff/adbind/pki` (AD CS enrollment and CRL retrieval).
* **AD and federated group authorization in `authz`.** Extend `server/authz` so
  administrators can reference Active Directory groups (`ad:...`) and Entra ID
  groups/roles (`entra:...`, `entra-role:...`) in `[groups]` and directly in
  `[/path]`, `[repo:/subpath]`, and `[:glob:...]` ACLs (including `~@group`
  negation), preserving Subversion 1.15.0 evaluation semantics and O(1)/LRU
  filtered-tree performance.
* **Enterprise PKI lifecycle and strong mTLS mapping.** Support automatic TLS
  server certificate enrollment and zero-downtime background renewal against
  AD CS (`MS-WCCE`, `MS-ICPR`, `MS-XCEP`), base + delta CRL enforcement for
  mTLS clients, and KB5014754-compliant mapping of client certificates to AD
  principals and their transitive AD groups.
* **Cloud SSO and native SSHD (`server/sshd`, `opkssh`, Entra ID).** Support
  native self-terminated SSHD mode in `gosvnserve` (`--ssh` / `--listen-ssh`,
  authenticating via `authorized_keys`/OpenSSH User CA, OpenPubkey `opkssh` PK
  Tokens, Kerberos `gssapi-with-mic`, or opt-in password), external-`sshd`
  `opkssh-verify` integration, and Microsoft Entra ID OAuth 2.0 / OIDC
  authentication on `gosvn-httpd` with native `Bearer` support in `gosvn` plus
  a `Basic` token/PAT bridge for stock `svn` and TortoiseSVN.
* **Compile-time feature selection (`gosvn_no_*` build tags) and fail-closed
  defaults.** Core protocol and storage packages (`auth`, `radav`, `rasvn`,
  `server`, `server/dav`, `server/svnproto`, `server/authz`) stay stdlib-only.
  Optional subsystems (`server/sshd`, `auth/kerberos`, `server/ad`,
  `server/ad/pki`, `server/oidc`, `server/opkssh`, `auth/tlsid` PKCS#12) can be
  compiled out cleanly with `-tags gosvn_no_*` (e.g. an SSHD-free `gosvnserve`
  or an AD-free `gosvn-httpd`; see §13.1 and
  [design-server.md](./design-server.md) §6.9). Mutual authentication,
  integrity, channel bindings (`tls-server-end-point`), replay caching, strong
  enctypes, strong certificate mapping, and fail-closed CRL checks are on by
  default.

### 1.2 Non-goals

* **NTLM and PKU2U.** `Negotiate` initiates and accepts Kerberos/SPNEGO only;
  peers offering only NTLM fail with `svn.ErrRANotAuthorized` (`401`).
* **Windows `API:` / `MSLSA:` ccache file parsing in pure-Go `gokrb5`.** On
  Windows, native `SSPI` (`SourceSSPI`) supersedes `MSLSA:` cleanly without
  needing LSA registry toggles (`AllowTGTSessionKey`).
* **Cleartext LDAP simple bind or OAuth2 ROPC.** Password verification against
  AD uses Kerberos AS preauthentication plus service-ticket verification
  (preventing KDC spoofing); Entra ID never accepts raw user passwords via the
  deprecated Resource Owner Password Credentials grant.
* **Legacy OpenSSL `Proc-Type: ENCRYPTED` traditional PEM keys.** Callers
   receive an actionable error instructing conversion via `openssl pkcs8 -topk8`.
* **HTTP `Negotiate` to a TLS-terminating `CONNECT` proxy.** Go's `net/http`
  performs `CONNECT` without exposing `407` challenges to a `RoundTripper`;
  plain-HTTP proxy `Proxy-Authenticate: Negotiate` is supported.
* **Custom HTTP wire extensions required by stock `svn`.** Stock Subversion
  clients (`libsvn_ra_serf`) must continue to work via standard `Negotiate`,
  mTLS, `svn+ssh://`, or `Basic` (carrying a JWT or scoped PAT).

---

## 2. Protocol and reference behaviour

| Surface | Reference (`svn` / `svnserve` / `mod_dav_svn`) | `go-svn` client (`gosvn` / `ra`) | `go-svn` server (`gosvn-httpd` / `gosvnserve`) |
|---------|------------------------------------------------|----------------------------------|------------------------------------------------|
| HTTP scheme selection | `http-auth-types` (`basic;digest;negotiate;ntlm`) | `bearer;negotiate;digest;basic` (`ntlm` ignored; `bearer` active when OIDC configured) | Per-location ordered schemes (`negotiate`, `bearer`, `basic`, mTLS) |
| HTTP Kerberos wire | RFC 4559 `WWW-Authenticate: Negotiate` (SPNEGO) | `gokrb5/v9/spnego` or `gokrb5/v9/gssapi/sspi` (`HTTP/<lower(host)>`) | `gokrb5/v9/spnego` + `service.VerifyAPREQWithResult` + `service.Cache` replay store |
| HTTPS channel binding | `ra_serf` / SSPI `tls-server-end-point` (RFC 5929) | Always attached on TLS (`gssapi.TLSServerEndPoint`) | Verified when `KERB_AP_OPTIONS_CBT` / bindings present; mandatory when `RequireChannelBinding=true` |
| `svn://` SASL GSSAPI | Cyrus SASL `GSSAPI` (RFC 4752, raw RFC 4121 tokens) | `spnego.NewKerberosMechanism` or `sspi.NewKerberosMechanism` (`svn/<lower(host)>`) | `service.VerifyAPREQWithResult` + `messages.NewAPRep` + `gssapi.SecurityContext` |
| `svn://` security layer | `[sasl] min-encryption` / `max-encryption` (`0`–`256`) | Prefers `confidentiality > integrity > none` | Honours `[sasl] min-encryption` and `max-encryption`; frames post-auth stream |
| Client mTLS | PKCS#12 (`ssl-client-cert-file`) + `svn.ssl.client-passphrase` (`svn.ssl.client-cert` is prompt-only in C `svn`) | PKCS#12 **and** PEM (`auth/tlsid`); `svn.ssl.client-passphrase` disk-cached identically (`svn.ssl.client-cert` optional in `DiskProvider`) | `adtls.ServerTLSConfig` + CRL check + AD KB5014754 or standalone SAN/CN/`[aliases]` mapping |
| Path `authz` groups | Static `[groups]` / `groups-db` only | — | Static `[groups]` **plus** `ad:...`, `entra:...`, `entra-role:...` on repos and subpaths |
| `svn+ssh://` (native SSHD & OIDC) | External `ssh` + system `sshd` | Zero-change (`ssh` presents keys, certs, `opkssh`, or GSSAPI) | Native `server/sshd` (`--listen-ssh`: pubkey/CA, `opkssh`, `gssapi-with-mic`) or external `sshd` + `gosvnserve opkssh-verify` |
| HTTPS Entra ID / OIDC | Apache `mod_auth_openidc` / OAuth PAT proxy | Native `Bearer` (Auth Code+PKCE, Device Code, Workload Identity) | Entra v2.0 JWT validation + `Basic` JWT/PAT bridge + Entra group/overage `authz` |

---

## 3. Architecture and dependency isolation

```mermaid
flowchart TB
  subgraph Client["Client (cmd/gosvn, client, ra)"]
    radav["radav<br/>Negotiate, Bearer, mTLS"]
    rasvn["rasvn<br/>SASL GSSAPI + RFC 4752 layer"]
    authpkg["auth (stdlib only)<br/>Baton, GSSProvider, BearerProvider"]
    tlsid["auth/tlsid<br/>PEM + PKCS#12"]
    ckrb["auth/kerberos<br/>gokrb5/v9 + sspi + pkinit"]
    coidc["auth/oidc<br/>PKCE, Device Code, Workload JWT"]
    radav & rasvn --> authpkg
    radav --> tlsid
    ckrb -. implements .-> authpkg
    coidc -. implements .-> authpkg
    ckrb --> tlsid
  end

  subgraph Server["Servers (cmd/gosvn-httpd, cmd/gosvnserve)"]
    dav["server/dav<br/>Negotiate, Bearer, Basic, mTLS"]
    svnp["server/svnproto<br/>SASL GSSAPI, EXTERNAL, CRAM-MD5"]
    sshd["server/sshd (!gosvn_no_sshd)<br/>Native SSH: pubkey/CA, opkssh, gssapi-with-mic"]
    srv["server (stdlib only)<br/>GSSAcceptor, CertAuthenticator,<br/>BearerAuthenticator, GroupResolver"]
    authz["server/authz (stdlib only)<br/>Authz + Subject{User, Groups}"]
    skrb["auth/kerberos (!gosvn_no_krb5)<br/>Standalone keytab acceptor"]
    sad["server/ad (!gosvn_no_ad)<br/>adbind/ad: kerberos, addns,<br/>adclient, directory, adtls"]
    spki["server/ad/pki (!gosvn_no_pki)<br/>adbind/pki: WCCE/ICPR/XCEP + CRL"]
    soidc["server/oidc (!gosvn_no_oidc)<br/>Entra v2.0 JWKS + Graph overage"]
    sopk["server/opkssh (!gosvn_no_opkssh)<br/>openpubkey PK Token verifier"]

    dav & svnp & sshd --> srv
    dav & svnp --> authz
    sshd --> svnp
    skrb -. implements .-> srv
    sad -. implements .-> srv
    spki --> sad
    soidc -. implements .-> srv
    sopk --> sshd & svnp
  end
```

### Design rules

1. **Protocol and `authz` packages never import third-party auth SDKs.**
   `auth`, `radav`, `rasvn`, `server`, `server/authz`, `server/dav`, and
   `server/svnproto` depend only on the Go standard library (plus tiny
   `auth/tlsid` in `radav` for PKCS#12). Callers embedding `ra` or `server`
   without importing `auth/kerberos`, `server/ad`, `server/oidc`, or
   `server/opkssh` do not link `gokrb5/v9`, `adbind`, or `openpubkey`.
2. **Shared `gokrb5/v9` foundation.** Both standalone Kerberos
   (`auth/kerberos`) and the Active Directory SDK
   (`github.com/otuschhoff/adbind/ad` and `adbind/pki`) target Go 1.26+ and
   standardize on `github.com/otuschhoff/gokrb5/v9` (`v9.7.14+`), eliminating
   duplicate Kerberos stacks or v8/v9 skew in the module graph.
3. **One authorization engine.** External group memberships from Kerberos PACs,
   AD LDAP (`tokenGroups` / `1.2.840.113556.1.4.1941`), Entra ID access tokens,
   and `opkssh` tunnel claims all normalize into `authz.Subject{User, Groups}`
   and flow through `server/authz`'s single path-trie evaluator.

---

## 4. Package layout (additions and touchpoints)

```
auth/
├── auth.go                  # + GSSProvider, GSSContext, GSSOptions, BearerProvider on Baton
├── gss_fake_test.go         # deterministic fake GSS initiator/acceptor + wrap/unwrap
├── tlsid/
│   ├── identity.go          # Load(ctx, path, passphraseFn) → *tls.Certificate (PEM + PKCS#12 dispatch)
│   ├── pkcs12_enabled.go    # (!gosvn_no_pkcs12) software.sslmate.com/src/go-pkcs12 decoder
│   └── pkcs12_disabled.go   # (gosvn_no_pkcs12) fail-fast build-tag stub
├── kerberos/                # imports github.com/otuschhoff/gokrb5/v9 (+ gssapi/sspi, pkinit)
│   ├── kerberos.go          # Client Provider: ccache, sspi, keytab, pkinit, password + coalescing
│   ├── source_sspi.go       # Windows SSPI initiator (Negotiate + raw KRB5) via gokrb5/v9/gssapi/sspi
│   ├── source_pkinit.go     # pkinit.FromPEM / FromPKCS12 / NewIdentity + KDC trust
│   ├── spnego.go            # SPNEGO initiator & standalone HTTP/GSS acceptor
│   ├── krb5mech.go          # RFC 4121 raw KRB5 initiator & acceptor + RFC 4752 sizing
│   └── keytab_acceptor.go   # Multi-SPN reloading keytab + service.Cache replay store
└── oidc/                    # pure-Go OAuth 2.0 / OIDC client (Entra ID, generic OIDC)
    ├── provider.go          # Auth Code + PKCE, Device Code (RFC 8628), Workload JWT exchange
    └── cache.go             # svn.oidc token cache (refresh + expiry)
radav/
├── authrt.go                # + "negotiate" and "bearer" challenge selection & per-origin state
├── negotiate.go             # SPNEGO legs, mutual-auth check, RFC 5929 tls-server-end-point
└── transport.go             # + TLSClientConfig.GetClientCertificate (cri.Context()) & identity cache
rasvn/
├── sasl.go                  # + GSSAPI mechanism selection & RFC 4752 security-layer handshake
└── sasl_layer.go            # length-prefixed Wrap/Unwrap io.ReadWriteCloser
server/
├── authn.go                 # Principal, GSSAcceptor, CertAuthenticator, BearerAuthenticator, GroupResolver
├── config.go                # + [sasl] use-sasl, min-encryption, max-encryption, keytab, service-principals
├── authz/
│   ├── model.go             # + Subject{User, Groups}, external group ACEs, ext globalRights
│   ├── parse.go             # + ParseOptions{AllowExternalGroups}, ad:/entra:/entra-role: selectors
│   └── check.go             # + CheckSubject, (repo, user, groupsDigest) filteredTree LRU key
├── svnproto/
│   ├── auth.go              # + SASL GSSAPI acceptor, tunnel group propagation, Subject wiring
│   └── sasl_layer.go        # server-side RFC 4752 length-prefixed Wrap/Unwrap stream
├── dav/
│   ├── access.go            # + Negotiate, Bearer, mTLS authenticators & Subject-aware AccessPolicy
│   └── oauth_pat.go         # optional /oauth2/start & /oauth2/callback minting scoped PATs for stock svn
├── ad/                      # imports github.com/otuschhoff/adbind/ad
│   ├── backend.go           # AD topology (addns), session pool (adclient), outbound kerberos lease
│   ├── authn.go             # Inbound SPNEGO/SASL acceptor + PAC SID extraction + HTTPS Basic-KRB5
│   ├── groups.go            # Authz group resolver: PAC fast-path + ReadTokenGroups / 1.2.840.113556.1.4.1941
│   ├── mtls.go              # adtls.ServerTLSConfig + KB5014754 strong cert→AD principal mapper
│   ├── crl.go               # Base + delta CRL cache/verifier (AD CS RPC, LDAP CDP, HTTP CDP, file)
│   └── pki/                 # imports github.com/otuschhoff/adbind/pki
│       └── manager.go       # Auto-enrollment & zero-downtime renewal (WCCE, ICPR, XCEP)
├── oidc/                    # (!gosvn_no_oidc)
│   ├── verifier.go          # OIDC discovery, JWKS cache, Entra v2.0 access-token & Basic-JWT verifier
│   └── graph_groups.go      # Optional Entra group overage resolver (_claim_names.groups)
├── sshd/                    # (!gosvn_no_sshd) native self-terminated SSH server for gosvnserve
│   ├── server.go            # SSH listener, host keys, session/exec-only hardening
│   ├── auth.go              # authorized_keys, OpenSSH User CA + KRL, gssapi-with-mic, opkssh, password
│   └── channel.go           # ssh.Channel → svnproto.Server.ServeConn bridge
└── opkssh/                  # (!gosvn_no_opkssh)
    └── verify.go            # OpenPubkey PK Token verifier (shared by server/sshd and opkssh-verify)
```

---

## 5. Core stdlib-only abstractions

### 5.1 Client interfaces in `auth`

```go
// GSSMechanism selects the wire framing of GSS context tokens.
type GSSMechanism uint8

const (
    GSSSPNEGO GSSMechanism = iota + 1 // RFC 4178 NegTokenInit/NegTokenResp (HTTP Negotiate)
    GSSKRB5                            // RFC 4121 raw Kerberos tokens (SASL GSSAPI)
)

type GSSOptions struct {
    Mechanism       GSSMechanism
    Target          string // "HTTP/host" or "svn/host"; lower-cased host, optional @REALM
    Mutual          bool   // request mutual authentication (default true)
    Integrity       bool   // request per-message integrity
    Confidentiality bool   // request per-message confidentiality
    Delegate        bool   // request credential delegation (default false)
    ChannelBinding  []byte // RFC 5929 tls-server-end-point raw application_data; nil on plain TCP
}

type GSSContext interface {
    Step(ctx context.Context, input []byte) (output []byte, done bool, err error)
    Established() bool
    Wrap(message []byte, confidential bool) ([]byte, error)
    Unwrap(token []byte) (message []byte, confidential bool, err error)
    MaxWrapSize(serverMax int, confidential bool) int
    InitiatorName() string // e.g. "alice@CORP.EXAMPLE.COM"
    Close() error
}

type GSSProvider interface {
    NewInitiator(ctx context.Context, options GSSOptions) (GSSContext, error)
}

// BearerChallenge carries RFC 6750 / OIDC discovery hints from WWW-Authenticate: Bearer.
type BearerChallenge struct {
    Origin           string
    Realm            string
    AuthorizationURI string // e.g. "https://login.microsoftonline.com/<tid>/oauth2/v2.0/authorize"
    ClientID         string
    Scope            string
    ErrorCode        string // e.g. "invalid_token", "insufficient_scope"
}

type BearerProvider interface {
    Token(ctx context.Context, challenge BearerChallenge) (accessToken string, err error)
    Invalidate(ctx context.Context, origin string) error
}
```

`auth.Baton` gains two optional fields (`GSS GSSProvider` and
`Bearer BearerProvider`). When nil, `Negotiate`, SASL `GSSAPI`, and `Bearer`
are not offered and existing `Basic`/`Digest`/`CRAM-MD5` behaviour is
unchanged. `ForSession` preserves both fields on session copies (and already
parses `store-ssl-client-cert-pp` / `store-ssl-client-cert-pp-plaintext` into
`Baton.passphrasePolicy`). In `radav/transport.go`, `hasHTTPAuthProvider` is
updated to return true when `callbacks.Auth.GSS != nil || callbacks.Auth.Bearer != nil`
(so headless GSS/OIDC callers without `Providers` or `Prompt.Simple` still
install `authRoundTripper`), and `customDefaultNeedsTransport` accounts for
client-certificate settings and prompts.

In `auth/tlsid`:

```go
// PassphraseFunc returns a mutable byte slice so Load can zero it via clear()
// immediately after key decryption. Called at most 3 times on ErrBadPassphrase.
type PassphraseFunc func(ctx context.Context, attempt int) (passphrase []byte, err error)

func Load(ctx context.Context, path string, passphrase PassphraseFunc) (*tls.Certificate, error)

var ErrBadPassphrase = errors.New("tlsid: incorrect passphrase")
```

### 5.2 Server interfaces in `server` and `server/authz`

```go
// Principal represents a verified caller identity and its normalized external groups.
type Principal struct {
    Username  string   // Canonical SVN author / authz username (after case folding)
    RawName   string   // Pre-folding principal (e.g. "alice@CORP.EXAMPLE.COM")
    Realm     string   // Kerberos realm or OIDC tenant/issuer
    SID       string   // AD objectSid ("S-1-5-21-...") or Entra oid UUID when known
    Groups    []string // Canonical external group keys (e.g. "ad:sid:S-1-5-...", "entra:...")
    Method    string   // "negotiate", "sasl-gssapi", "mtls", "mtls-ad", "bearer", "basic", "cram-md5", "external"
}

type AcceptorOptions struct {
    Mechanism      auth.GSSMechanism
    ChannelBinding []byte // RFC 5929 tls-server-end-point from *tls.ConnectionState
}

type GSSAcceptorSession interface {
    Step(ctx context.Context, input []byte) (output []byte, done bool, err error)
    Principal() Principal
    Wrap(message []byte, confidential bool) ([]byte, error)
    Unwrap(token []byte) (message []byte, confidential bool, err error)
    MaxWrapSize(clientMax int, confidential bool) int
    Close() error
}

type GSSAcceptor interface {
    NewSession(ctx context.Context, options AcceptorOptions) (GSSAcceptorSession, error)
}

type CertAuthenticator interface {
    AuthenticateClientCert(ctx context.Context, state tls.ConnectionState) (*Principal, error)
}

type BearerAuthenticator interface {
    AuthenticateBearer(ctx context.Context, rawToken string) (*Principal, error)
    WWWAuthenticateHeader() string
}

// GroupResolver translates authz group specifiers (e.g. "ad:CORP\\SVN-Admins")
// into canonical keys ("ad:sid:S-1-5-21-...") and resolves a user's memberships
// when authentication did not already supply them (e.g. tunnel or local Basic).
type GroupResolver interface {
    CanonicalizeSpec(ctx context.Context, spec string) (canonicalKey string, err error)
    ResolveGroups(ctx context.Context, p Principal) ([]string, error)
}
```

In `server/authz`:

```go
type Subject struct {
    User   string   // "" for anonymous
    Groups []string // canonicalized external group keys
}

type ParseOptions struct {
    // AllowExternalGroups permits "ad:", "entra:", and "entra-role:" group
    // selectors in [groups] and ACL entries. False preserves strict Subversion
    // 1.15.0 syntax.
    AllowExternalGroups bool
    // CanonicalizeGroup optionally normalizes external group tokens at parse
    // time (e.g. resolving "ad:CORP\\Devs" → "ad:sid:S-1-5-21-...").
    CanonicalizeGroup func(spec string) (string, error)
}

func ParseWithOptions(rules io.Reader, groups io.Reader, opts ParseOptions) (*Authz, error)
func (a *Authz) CheckSubject(repo, path string, subj Subject, required Access) bool
```

`Authz.Check(repo, path, user, required)` delegates to
`a.CheckSubject(repo, path, Subject{User: user}, required)`, keeping existing
callers source-compatible.

---

## 6. Client authentication (`gokrb5/v9`, SSPI, PKINIT, mTLS)

### 6.1 Credential acquisition methods (`auth/kerberos`)

`auth/kerberos` supports every client authentication method exposed by
`github.com/otuschhoff/gokrb5/v9` and `github.com/otuschhoff/adbind/ad/kerberos`:

| Source (`Source`) | Backing implementation | Platforms | Details |
|-------------------|------------------------|-----------|---------|
| `ccache` | `gokrb5/v9/credentials` (`NewFromCCache` / `NewFromDefaultCCache`) | Linux, macOS, Windows | Supports `FILE:`, `DIR:`, `MEMORY:`, `KCM:` (macOS native `kinit` / Kerberos.app and Linux `sssd-kcm` Unix socket), and `KEYRING:` (Linux kernel keyring). Optional `CCacheWriteBack` appends newly acquired service tickets to `FILE:` caches on Linux. Note: imported ccache TGTs are not auto-renewed; expired TGTs fall through to the next configured source. |
| `sspi` | `gokrb5/v9/gssapi/sspi` (`NewNegotiateMechanism`, `NewKerberosMechanism`) | Windows (`amd64`, `arm64`, `CGO_ENABLED=0`) | Calls Win32 `secur32.dll` via pure-Go syscalls (`github.com/alexbrainman/sspi`). Acquires the current logged-on user's LSA/CloudAP/Windows Hello/smartcard Kerberos credentials automatically, or explicit credentials via `sspi.WithUserCredentials(domain, user, pw)` when `--username`/`--password` are supplied. Returns `sspi.ErrUnsupportedPlatform` on non-Windows. |
| `keytab` | `gokrb5/v9/keytab` + `client.NewWithKeytab` | All | Reads `Options.Keytab`, `KRB5_CLIENT_KTNAME`, or `krb5.conf` `default_client_keytab_name`. Supports explicit `Principal` (`user@REALM`), custom `PrincipalSelector`, lazy on-demand TGT refresh (no background renewal goroutines, so dropping a `Provider` without `Close()` never leaks goroutines), and file-digest generation tracking on keytab rotation. |
| `pkinit` | `gokrb5/v9/pkinit` (`FromPEM`, `FromPKCS12`, `NewIdentity`) + `client.PKINITIdentity` | All | Acquires a TGT via RFC 4556 asymmetric preauthentication. Loads PEM or PKCS#12 certificates/keys through `auth/tlsid` (reusing passphrase config/cache/prompt) or accepts an external `crypto.Signer` (e.g. hardware token / YubiKey PIV / OS key signer wrapper). Verifies KDC certificate trust against `PKINITTrust` (`*x509.CertPool` or system roots). |
| `password` | `gokrb5/v9/client.NewWithPassword` | All | Opt-in (`PasswordLogin=true` or `--krb5-source=password`). Prompts via `Prompt.Simple(ctx, "<krb5:REALM>", defaultUser, maySave=false)` or reads `--password-from-stdin`. Supports `PA-ENC-TIMESTAMP` and `PA-FX-FAST` armoring (`client.DisablePAFXFAST(false)`). Never written to `~/.subversion/auth`; password bytes are zeroed after key derivation. |

```go
type Source string

const (
    SourceAuto     Source = ""
    SourceKeytab   Source = "keytab"
    SourcePKINIT   Source = "pkinit"
    SourceCCache   Source = "ccache"
    SourceSSPI     Source = "sspi"
    SourcePassword Source = "password"
)

type Options struct {
    Source          Source   // narrows SourceMethods to a single method when non-empty
    SourceMethods   []Source // nil → automatic platform order (see §6.2)
    Krb5Conf        string   // overrides KRB5_CONFIG; falls back to DNS/domain KDC discovery
    KDCs            func(ctx context.Context, realm string) ([]string, error)
    CCache          string   // overrides KRB5CCNAME
    CCacheWriteBack bool     // Linux FILE: service-ticket write-back
    Keytab          string   // overrides KRB5_CLIENT_KTNAME
    Principal       string   // "user@REALM" (or "DOMAIN\\user" for SSPI)
    PasswordLogin   bool     // appends SourcePassword to default SourceMethods
    PKINITCertFile  string   // PEM bundle or PKCS#12 archive for PKINIT
    PKINITKeyFile   string   // optional separate PEM private key for PKINIT
    PKINITSigner    crypto.Signer // optional external hardware/OS signer for PKINIT
    PKINITRoots     *x509.CertPool
    AllowWeakCrypto bool     // permits rc4-hmac / des3 when true (default false)
    RequireMutual   bool     // fails HTTP Negotiate when server omits final AP-REP token
    NoPreemptive    bool     // disables preemptive per-request Negotiate headers
    SPNOverride     map[string]string
    Logger          *slog.Logger
}
```

### 6.2 Credential resolution order (`SourceAuto`)

When `SourceMethods` is nil, `auth/kerberos` evaluates sources lazily on the
first `NewInitiator` call in deterministic order (matching `adbind/ad/adcli`
precedence):

1. **Explicit `Keytab`** (if `Options.Keytab != ""` or `KRB5_CLIENT_KTNAME` is set).
2. **Explicit `PKINIT`** (if `PKINITCertFile != ""` or `PKINITSigner != nil`).
3. **Explicit or active `CCache`** (`Options.CCache` → `KRB5CCNAME` → platform
   default `FILE:`/`DIR:`/`KCM:`/`KEYRING:` when non-expired).
4. **Platform SSO / implicit keytab**:
   * On **Windows**: `SourceSSPI` (current Windows logon session; if
     `Baton.DefaultPassword != nil`, passes `sspi.WithUserCredentials`).
   * On **Unix**: `krb5.conf` `default_client_keytab_name` if readable.
5. **Opt-in `Password`**: if `PasswordLogin` is enabled, prompts via
   `Prompt.Simple` (`<krb5:REALM>`).

Each skipped or failed source is recorded with structured diagnostics; if all
sources fail, `NewInitiator` returns `svn.ErrRASerfGSSAPIInitialisationFailed`
listing the attempted sources without leaking secrets. When `!AllowWeakCrypto`,
permitted enctypes are restricted to AES-CTS-HMAC-SHA1 (`17`, `18`) and
AES-CTS-HMAC-SHA2 (`19`, `20`, RFC 8009).

**Concurrency coalescing and context control**:

* Because `radav` runs concurrent requests per origin (e.g. 4-worker skelta
  `GET` prefetching), `auth/kerberos.Provider` coalesces concurrent cold-start
  TGT acquisitions, interactive `Prompt.Simple` / PKINIT passphrase prompts,
  on-demand TGT refreshes (triggered when `now` approaches TGT `EndTime`, with
  `gokrb5` background auto-renewal disabled so embedders never leak goroutines),
  and per-SPN TGS exchanges (`ServiceTicket`) using in-flight call coalescing
  (matching `server.configPool`).
* All KDC (`AS-REQ`/`TGS-REQ`) TCP/UDP exchanges and `KCM:` Unix-socket calls
  enforce `ctx` deadlines and cancellation promptly.

### 6.3 HTTP `Negotiate` initiator and TLS channel binding (`radav`)

* **Scheme admission & token bounds**: `selectAuthChallenge` ranks schemes
  `bearer (5) > negotiate (4) > digest (3) > basic (2)` filtered by
  `http-auth-types` (default `basic;digest;negotiate`). `Negotiate` challenges
  have no `realm=` attribute, bypassing the Digest/Basic empty-realm filter.
  Inbound `WWW-Authenticate` / `Authorization: Negotiate` tokens are capped at
  `64 KiB` before base64 decoding.
* **Concurrency & race safety in `authRoundTripper`**: `RoundTrip` runs
  concurrently without holding `originLock` during normal network I/O. Because
  `auth.GSSContext` is not safe for concurrent use, `authState` stores only
  immutable per-origin markers (`scheme: "negotiate"` / `"bearer"` and the last
  observed TLS channel-binding digest); each `GSSContext` is strictly stack-local
  to a single `RoundTrip` invocation (`defer gss.Close()`). Concurrent `401`
  `BearerProvider.Token` refreshes and multi-leg (`!done`) `Negotiate` exchanges
  serialize under `originLock` so parallel callers never open duplicate browser
  tabs or interleave legs on pooled HTTP/1.1 keep-alive connections.
* **Pure-Go path (`gokrb5/v9/spnego`)**: constructs a per-request context with
  `GSSAPIFlags` (`ContextFlagMutual | ContextFlagInteg | ContextFlagConf`, plus
  `ContextFlagDeleg` gated on ticket `ok-as-delegate`) and `ChannelBindings`
  computed via `gssapi.TLSServerEndPoint(tlsState)` (RFC 5929).
* **Windows SSPI path (`gokrb5/v9/gssapi/sspi`)**: uses
  `sspi.NewNegotiateMechanism(sspi.WithFlags(flags))` driving `InitSecContext`
  with target `"HTTP/" + host` and `SECBUFFER_CHANNEL_BINDINGS` populated from
  the same RFC 5929 `tls-server-end-point` digest.
* **Channel-binding caching & panic-safe hash selection**: Go's `net/http`
  constructs `Authorization` headers before `http.Transport` selects a pooled
  connection (`httptrace.GotConn` is observation-only and cannot pin retries).
  `radav` caches the origin's `tls-server-end-point` digest per `canonicalOrigin`
  from initial `OPTIONS` discovery (`response.TLS`) — enabling preemptive
  `Negotiate` with channel bindings — and refreshes it on any `401`
  `response.TLS`, restarting the context once if a load-balanced backend rotates
  its leaf certificate. Digest computation uses an exhaustive, panic-safe switch
  over `x509.SignatureAlgorithm` (SHA-256 for MD5/SHA-1/SHA-256/RSAPSS-256,
  SHA-384/SHA-512 for SHA-384/SHA-512/PureEd25519 per RFC 5929 §4.1 & RFC 8419,
  never calling `crypto.Hash(0).New()`).
* **Mutual verification**: on a 2xx/3xx/4xx non-401 response carrying
  `WWW-Authenticate: Negotiate <token>`, `Step(token)` verifies the AP-REP and
  SPNEGO `MechListMIC`; verification failure drains/closes the body and returns
  `svn.ErrAuthnFailed`.

### 6.4 `svn://` SASL `GSSAPI` initiator (`rasvn`)

Mechanism preference in `rasvn/sasl.go` becomes:
`EXTERNAL` (tunnel) → `ANONYMOUS` (if offered) → `GSSAPI` (if `Auth.GSS != nil`)
→ `CRAM-MD5` → `PLAIN` (confidential transport only).

RFC 4752 exchange:

1. `Step(nil)` emits the raw RFC 4121 `KRB_AP_REQ` token (`GSSKRB5`,
   target `"svn/" + lower(host)`), driven by
   `spnego.NewKerberosMechanism(cl, opts)` (pure Go) or
   `sspi.NewKerberosMechanism(opts...)` (Windows SSPI).
2. Server `step` carries the mutual `KRB_AP_REP` token; `Step(apRep)` verifies
   `messages.APRep.Verify(authenticator, sessionKey)` (or completes SSPI
   `InitSecContext`) and establishes the `gssapi.MessageProtector` /
   `sspi` `SplitMessageProtector` security context (`done = true`).
3. Next server `step` is RFC 4752's wrapped 4-byte security-layer offer
   `[bitmask][serverMax:3]`. Client `Unwrap`s (`confidential=false`), intersects
   with client policy (`confidentiality > integrity > none` on TCP), computes
   `ourMax` (clamped to `16 MiB`), and replies with
   `Wrap([chosenLayer][ourMax:3], confidential=false)` (empty `authzid`, as
   `svnserve` derives identity from the Kerberos principal).
4. Upon `( success ( ) )`, if `chosenLayer != none`:
   * Verify that the pre-SASL `conn.reader` has no unread buffered bytes beyond
     the `( success ( ) )` frame (RFC 4752 forbids pipelining application data
     before SASL completion; rejecting unexpected trailing bytes prevents silent
     stream corruption both on initial connect and on mid-session `ANONYMOUS` →
     `GSSAPI` write-upgrade re-authentication).
   * Wrap `conn.stream` in `saslLayerConn` (`uint32` big-endian length prefix +
     `Wrap` chunks of at most `MaxWrapSize(serverMax, confidential)` plaintext
     bytes so the wrapped token never exceeds `serverMax`, rejecting inbound
     frame lengths `== 0`, `> ourMax`, or `> 16 MiB` before allocation) and
     reset `conn.reader`/`conn.writer` atop `saslLayerConn` before reading the
     repository greeting or command response tuple.
   * Because `rasvn.connection` serializes stream use under `conn.mu`,
     `saslLayerConn` reuses per-connection read/write frame buffers rather than
     allocating per frame.

### 6.5 Client mTLS (`auth/tlsid` and `radav/transport.go`)

`auth/tlsid.Load(ctx, path, passphraseFn)` auto-detects PEM bundles (RSA, ECDSA
P-256/P-384/P-521, Ed25519; unencrypted or PBES2/PKCS#8-encrypted) and PKCS#12
archives (via `software.sslmate.com/src/go-pkcs12` behind `!gosvn_no_pkcs12`,
supporting OpenSSL 3 AES-256-CBC/SHA-256 and legacy 3DES/RC2), zeroing temporary
passphrase byte slices after decryption.

In `radav/transport.go`:

* **Stdlib HTTP/2-compatible wiring (no custom `DialTLSContext`)**: setting a
  custom `http.Transport.DialTLSContext` disables Go's built-in HTTP/2 setup.
  Instead, `newTransport` configures `httpTransport.TLSClientConfig.GetClientCertificate`
  directly and obtains the dial/request cancellation context from
  `(*tls.CertificateRequestInfo).Context()`, preserving native HTTP/2
  negotiation and composing cleanly with `VerifyConnection` server-cert trust.
* **Coalesced, stat-stamped identity cache**: loaded `*tls.Certificate`s are
  cached on `transport` keyed by `(path, mtime, size)` with in-flight coalescing
  so concurrent TLS handshakes never double-prompt for a passphrase and rotated
  certificates on disk reload automatically.
* **Subversion cache parity**: C Subversion (`ssl_client_cert_providers.c`)
  persists `svn.ssl.client-passphrase` on disk (governed by
  `Baton.ForSession`'s `passphrasePolicy`) while its `svn.ssl.client-cert`
  providers are config/prompt-only (`save_credentials = NULL`). `go-svn`
  matches `svn.ssl.client-passphrase` byte-for-byte for cross-client cache
  interoperability and supports `svn.ssl.client-cert` when `MaySave` is set.
  `auth/kerberos` PKINIT reuses the same `auth/tlsid` loader and passphrase flow.

---

## 7. Server Kerberos/GSSAPI and Active Directory backend

### 7.1 Deployment tiers: standalone `gokrb5/v9` vs Active Directory `adbind/ad`

Servers support two interchangeable backends implementing `server.GSSAcceptor`:

1. **Standalone Kerberos (`auth/kerberos.NewServerAcceptor`)**:
   * Depends **only** on `github.com/otuschhoff/gokrb5/v9`.
   * Requires only a service keytab (`0600` permissions); requires **no** LDAP
     server, domain join daemon, or `krb5.conf` on the server host.
   * Works with Active Directory, MIT krb5, Heimdal, FreeIPA, and Samba KDCs.
   * Optionally extracts AD group SIDs directly from the KDC-signed Kerberos
     PAC (`(*credentials.Credentials).GetADCredentials()`) even without an LDAP
     connection when `authz` rules reference raw SIDs (`ad:S-1-5-21-...`).
2. **Active Directory Backend (`server/ad.NewBackend`)**:
   * Uses `github.com/otuschhoff/adbind/ad` (`ad/kerberos`, `ad/addns`,
     `ad/adclient`, `ad/directory`, `ad/adtls`) and optionally
     `github.com/otuschhoff/adbind/pki`.
   * Discovers site-local Domain Controllers and Global Catalogs via `ad/addns`
     SRV/topology qualification and maintains bounded, controller-pinned
     LDAPS / StartTLS+GSSAPI directory sessions via `ad/adclient` authenticated
     with the server's own keytab (`ad/kerberos.New` + `Acquire`).
   * Adds human-readable AD group names/DNs in `authz`, LDAP `tokenGroups` /
     `1.2.840.113556.1.4.1941` resolution, mTLS-to-AD principal mapping, CRL
     verification, AD CS server TLS auto-enrollment, and optional HTTPS `Basic`
     fallback verified via Kerberos preauthentication.

### 7.2 Keytabs and multi-SPN service offering

A single Subversion server frequently answers under multiple hostnames (e.g.
node FQDN `svn01.corp.example.com`, load-balancer VIP `svn.corp.example.com`,
and protocol schemes `https://` + `svn://`).

* **Multi-SPN keytab loading**: `KeytabAcceptor` loads a keytab containing any
  number of SPNs and encryption types (`HTTP/svn.corp.example.com@CORP.EXAMPLE.COM`,
  `HTTP/svn01.corp.example.com@CORP.EXAMPLE.COM`,
  `svn/svn.corp.example.com@CORP.EXAMPLE.COM`, etc.).
* **SPN scoping**:
  * When `ServicePrincipals` is empty, all principals in the dedicated service
    keytab are accepted (`gokrb5/v9/service` default), enabling seamless DNS
    alias/VIP failover.
  * When a host keytab (`/etc/krb5.keytab`) is shared with other daemons,
    operators set `ServicePrincipals` (`service.ServicePrincipals(...)`), e.g.
    `["HTTP/svn.corp.example.com"]` on `gosvn-httpd` and
    `["svn/svn.corp.example.com"]` on `gosvnserve`, rejecting tickets issued for
    unrelated host SPNs (`KRB_AP_ERR_NOT_US`).
* **Hot reload and key erasure**: keytabs are polled by `(mtime, size, sha256)`
  stamp (matching `server/config.go`). Replaced keytabs swap atomically for new
  connections while in-flight handshakes finish on the previous generation;
  `Close()` zeroes key material in memory (matching `ad/kerberos.Acceptor.Close`).
* **Provisioning SPNs with `adbind`**: on AD-joined hosts, operators can
  provision the machine/service account, generate the keytab, and transactionally
  register `HTTP/<fqdn>` and `svn/<fqdn>` SPNs using `adbind`'s `adctl` CLI
  (`pkg/join.Run`, `AddSPN`, `ListSPNs`), or supply a keytab from `msktutil` /
  `ktpass`.

### 7.3 HTTP `Negotiate` acceptor in `server/dav`

`server/dav/access.go` extends `AccessPolicy` to compose `Negotiate`, `Bearer`,
mTLS, and `Basic`:

* Under `SatisfyAny` (`mixed` mode), anonymous-allowed reads proceed without
  challenging when `Authorization` is absent; write methods (`IsWriteMethod`)
  or denied anonymous paths return `401 Unauthorized` with multiple
  `WWW-Authenticate` headers (`Negotiate`, `Bearer ...`, `Basic realm=...`) in
  configured order.
* Incoming `Authorization: Negotiate <b64>` tokens (capped at `64 KiB` before
  base64 decoding; `NTLM` Type 1 `NTLMSSP\x00` tokens are rejected cleanly with
  `401`) run through `GSSAcceptor` (`Mechanism: GSSSPNEGO`,
  `ChannelBinding: tlsServerEndPoint(r.TLS)`), always calling `session.Close()`
  when done (any multi-leg `!done` continuation state is bounded in a short-lived
  `30s` LRU capped at `1024` entries):
  * `gokrb5/v9/service.VerifyAPREQWithResult` enforces ticket/authenticator
    timestamps, keytab decryption, SPN allowlist, `service.Cache` 32-shard
    bounded replay detection (`KRB_AP_ERR_REPEAT`), MS-KILE
    `KERB_AP_OPTIONS_CBT` channel bindings, and PAC signature verification
    (`KDC_VERIFY` / server checksum).
  * The mutual-auth response token (`NegTokenResp` with `AP-REP` +
    `MechListMIC`) is attached as `WWW-Authenticate: Negotiate <b64>` on the
    HTTP response.
  * Principal normalization: configurable mapping (`local` strips `@REALM` when
    realm matches `DefaultRealm`, yielding `"alice"`; `full` keeps
    `"alice@CORP.EXAMPLE.COM"`; `netbios` maps via AD domain to
    `"CORP\\alice"`), followed by `AccessPolicy.username` case folding.

### 7.4 `svn://` SASL `GSSAPI` acceptor in `server/svnproto`

`server/config.go` replaces the current `[sasl] use-sasl = true` stub with full
parsing of `[sasl]`:

* `use-sasl = true|false`
* `min-encryption = 0..256` (default `0`: `0` permits `none`, `1` requires at
  least `integrity`, `>1` up to `256` requires `confidentiality`, matching Cyrus
  SASL SSF semantics in `svnserve`)
* `max-encryption = 0..256` (default `256`)
* `keytab = /path/to/svn.keytab` (relative to `conf/` or absolute; server-wide
  default via `--keytab`)
* `service-principals = svn/svn.corp.example.com, ...`

When `chosenLayer != none` completes after writing `( success ( ) )` and
flushing `c.writer`, `server/svnproto` verifies `c.reader` has zero unread
buffered bytes (rejecting pre-SASL pipelined bytes per RFC 4752) before
replacing the connection stream with `saslLayerConn` (reusing per-connection
frame buffers and enforcing `0 < frameLen <= min(ourMax, 16 MiB)`).

> **Implementation note (`gokrb5/v9` vs `adbind/ad/kerberos/gssapi`):**
> `adbind/ad/kerberos.Acceptor` (`NegotiateSASL`) intentionally targets TLS
> transports (RFC 4752 layer `none` only) and omits a cross-session AP-REQ
> replay cache. Because `svn://` runs over plain TCP and requires both
> cross-connection replay protection and `auth-int`/`auth-conf` encryption
> layers, `go-svn` implements its SASL `GSSAPI` acceptor directly atop
> `gokrb5/v9/service.VerifyAPREQWithResult` (sharing the process-wide
> `service.Cache` replay store and PAC decoder), `messages.NewAPRep`, and
> `gokrb5/v9/gssapi.SecurityContext` (`Wrap`/`Unwrap`), while still feeding the
> resulting `Principal` (including PAC SIDs) into `server/ad` when AD mode is
> active.

### 7.5 Optional HTTPS `Basic` against AD (Kerberos preauth + KDC verification)

For legacy HTTP clients or scripts unable to use `Negotiate` or mTLS against an
AD-backed `gosvn-httpd`:

* **HTTPS mandatory** (refused on plain HTTP unless `--insecure-allow-http-basic`
  is set for isolated testing).
* Verifies `(username, password)` by performing a `gokrb5/v9` AS exchange
  (`PA-FX-FAST` when available) **and** acquiring + verifying a service ticket
  against `gosvn-httpd`'s own keytab (`VerifyAPREQWithResult`). This prevents
  Zanotti/KDC-spoofing attacks and extracts the KDC-signed PAC in the same
  exchange!
* Caches successful verifications in a bounded in-memory TTL+LRU map keyed by
  `HMAC-SHA256(ephemeralBootKey, username || "\x00" || password)` (default TTL
  `60s`, max `4096` entries, O(1) intrusive LRU eviction, and in-flight call
  coalescing per HMAC key so concurrent HTTPv2 commit/read bursts from scripts
  trigger a single KDC exchange rather than a stampede; plaintext passwords are
  never stored).

---

## 8. Active Directory (and external) group authorization in `authz`

### 8.1 `authz` syntax for AD and federated groups

When an external `GroupResolver` (`server/ad` or `server/oidc`) is configured,
`server/authz` enables `ParseOptions{AllowExternalGroups: true}`. External
groups can be bound to Subversion group names in `[groups]` / `groups-db` or
referenced directly in repository and subpath sections:

```ini
[aliases]
svc-build = svc_jenkins@CORP.EXAMPLE.COM

[groups]
# Active Directory groups by SID (rename-proof), NETBIOS\sAMAccountName, UPN, or DN:
svn-admins     = ad:S-1-5-21-3623811015-3361044348-30300820-512, ad:CORP\SVN-Admins
platform-devs  = ad:CN=Platform-Devs,OU=Engineering,DC=corp,DC=example,DC=com
contractors    = ad:CORP\External-Contractors

# Hybrid AD + Microsoft Entra ID group (works identically across Kerberos, mTLS, Bearer, opkssh):
release-leads  = @svn-admins, ad:CORP\Release-Leads, entra:4f6b2c90-81a4-4c3f-9d11-0192837465ab, &svc-build

# Global default across all repositories
[/]
* =
$authenticated = r
@contractors =

# Whole-repository rule
[core-banking:/]
$authenticated =
@platform-devs = r
@svn-admins = rw

# Subpath rules & negation (~@group)
[core-banking:/trunk]
@platform-devs = rw
~@contractors = r

[core-banking:/trunk/compliance/keys]
@platform-devs =
@svn-admins = rw

# Glob subpath rule + direct external group token
[core-banking:glob:/tags/**]
@platform-devs = r
@release-leads = rw
@ad:CORP\QA-Signoff = r
```

Key syntax properties:

* **Explicit `ad:` / `entra:` / `entra-role:` prefix.** Requiring an explicit
  scheme prefix preserves Subversion's strict fail-closed parse check for
  ordinary `@typo` local groups (`Undefined group '@typo'`).
* **Full feature composition.** External groups participate in nested `@group`
  expansion, `groups-db` separation, `&alias` combination, `~@group` inversion,
  `[repo:/subpath]` overrides, and `[:glob:...]` rules with zero special cases
  in path traversal.

### 8.2 `server/authz` evaluation and caching invariants

Inspecting `server/authz/model.go` and `server/authz/check.go` reveals two
critical invariants that `CheckSubject` must preserve:

1. **Global rights fast-path (`a.ext *globalRights`)**:
   In Subversion 1.15.0's `resolve_global_rights` (`check.go:53–73`), a user
   not explicitly named in `a.users` inherits only `a.neg` and `a.authn`. If an
   ACL grants `rw` solely via an external group (`@platform-devs = rw`), an AD
   member `"bob"` not listed by name in the `authz` file would have
   `limits.max == 0` unless external-group ACLs are accounted for!
   * **Design**: `ace` gains `externalKeys []string` (nil for purely static
     groups/users). `Authz` gains `ext *globalRights`, updated in `accumulate`
     whenever any ACE on an ACL carries non-empty `externalKeys` (or is
     inverted). In `global(repo, subj)`: when `len(subj.Groups) > 0`, `a.ext`
     is combined into `result.max` (and `a.neg` for `min` bounds), guaranteeing
     no false-negative short-circuit while preserving O(1) rejection for
     repositories where even external groups have no write grant.
2. **Filtered-tree LRU key (`[2]string` → `treeCacheKey`)**:
   `Authz.tree` (`check.go:118`) caches up to `maxFilteredTrees = 256`
   per-user pruned tries. With external groups, two requests for the same
   username after an AD group change — or an anonymous vs group-bearing subject
   — could differ if keyed only by `(repo, user)`.
   * **Design**: change the LRU map key to
     `type treeCacheKey struct { repo, user string; groupsHash [32]byte }`,
     where `groupsHash` is `sha256` over length-prefixed sorted unique
     `subj.Groups` (zero `[32]byte{}` when `len(subj.Groups) == 0`).
   * Inside `c.forSubject(subj)`: an ACE matches if `e.name == subj.User`,
     `e.members[subj.User]`, or any `k` in `e.externalKeys` is in `subj.Groups`;
     `if match != e.inverted { g.add(e.bits) }`.
   * Once the `filteredTree` is built for `(repo, user, groupsHash)`, every
     `CheckSubject` / `Recursive` / `Log` / `Update` path check runs at the
     **exact same pure-in-memory speed** as static Subversion `authz`!

### 8.3 Active Directory group resolution pipeline (`server/ad`)

`server/ad` normalizes every AD group to its immutable Security Identifier
(`"ad:sid:S-1-5-21-..."`) so group renames or OU moves never silently break
ongoing sessions:

1. **Authz group specifier compilation (`CanonicalizeSpec`)**:
   * `ad:S-1-...` → validated SID syntax, normalized directly to
     `ad:sid:S-1-...` (zero LDAP calls required!).
   * `ad:DOMAIN\Name`, `ad:Name@domain`, `ad:CN=...`, or `ad:Name` → resolved
     via `ad/adclient` LDAP search (`sAMAccountName`, `distinguishedName`,
     `cn`/`userPrincipalName`) to `objectSid`, cached in a background-refreshed
     specifier table (TTL `15m`; unresolved AD group names fail closed by
     matching nobody and logging an operator warning, or fail config load when
     `StrictGroupResolution = true`).
2. **Request-time user group extraction**:
   * **Fast path — Kerberos PAC (0 LDAP queries)**:
     `gokrb5/v9` decodes `PAC_LOGON_INFO` (`KerbValidationInfo`) from the
     KDC-verified service ticket. `server/ad` collects:
     * User's primary group SID (`DomainSID + "-" + PrimaryGroupID`),
     * `GetGroupMembershipSIDs()` (domain global & universal groups),
     * `ExtraSIDs` (forest/cross-domain universal groups & SID history,
       filtering quarantined SIDs if configured),
     * `ResourceGroupSIDs` (domain-local resource groups when KDC populated
       `PAC_RESOURCE_GROUPS`).
     * Optionally, if `ResolveDomainLocalViaLDAP = true` (needed when the
       server's domain has domain-local groups wrapping users from a trusted
       forest and the ticket lacks resource-group SIDs), `server/ad` supplements
       with `ad/directory.ReadTokenGroups`.
   * **Directory path — mTLS, HTTPS Basic, or PAC-less cross-realm tickets (1 LDAP read)**:
     * Resolves principal to `(userDN, userSID, primaryGroupID)` via
       `ad/directory.ResolveKerberosAccount` or the mTLS mapper (§9.3).
     * Calls `ad/directory.ReadTokenGroups(ctx, searcher, userDN)` (single
       `BASE`-scope read of AD's constructed `tokenGroups` attribute, returning
       all transitive security group SIDs including primary group!).
     * If `IncludeDistributionGroups = true` (for non-security LDAP groups in
       `authz`), additionally calls `ad/directory.EffectiveUserGroups` using
       `LDAP_MATCHING_RULE_IN_CHAIN` (`1.2.840.113556.1.4.1941`).
     * Cached in a bounded TTL+LRU cache keyed by `userSID` (`TTL = 5m`,
       negative `TTL = 30s`, max `8192` principals, with in-flight coalescing
       across concurrent requests for the same `userSID` — matching `CanonicalizeSpec`
       and CRL/JWKS caches — so cache expiry under load never causes an LDAP
       stampede against Domain Controllers).
   * **Multi-domain / forest scope**: `ad/directory` queries are naming-context
     scoped by design; `server/ad` configures explicit per-domain / Global
     Catalog (`:3269`) endpoints in `ad/adclient` for multi-domain forests and
     never implicitly chases untrusted LDAP referrals.

---

## 9. Server PKI (re-)enrollment, CRL verification, and mTLS principal mapping

### 9.1 Automatic TLS server certificate enrollment and renewal (`server/ad/pki`)

When `gosvn-httpd` (or a future TLS-wrapped `gosvnserve`) runs in an Active
Directory environment with Enterprise PKI (AD CS), `server/ad/pki` eliminates
manual certificate provisioning using `github.com/otuschhoff/adbind/pki`:

1. **CA discovery**: if no explicit CA endpoint is configured, calls
   `ad/directory.ListEnrollmentServices` in the AD Configuration naming context
   (or `pki.GetXCEPPolicies` for HTTPS CEP/CES) to locate authorized Enterprise
   CAs offering the configured certificate template (default `"WebServer"` or
   `"Machine"`).
2. **Key & CSR generation**: calls `pki.GenerateKeyAndCSR(pki.CSRSpec{...})`
   producing an ECDSA P-256/P-384 or RSA-3072 private key and PKCS#10 CSR
   carrying configured `DNSNames` (all VIP and node FQDNs) and `ServerAuth` EKU.
3. **Enrollment transport**: authenticates with the server's `ad/kerberos`
   machine/service credentials over `pki.OpenWCCE` (`MS-WCCE` DCOM/RPC) with
   automatic fallback to `pki.OpenICPR` (`MS-ICPR` RPC over SMB/named pipe) or
   CEP/CES. If the CA returns `CR_DISP_UNDER_SUBMISSION` (manager approval
   required), persists the pending `RequestID` and private key (`0600`) and
   polls with bounded exponential backoff.
4. **Trust chain synchronization**: fetches the issuing CA chain via
   `WCCESession.GetCACert(ctx, fchain)` and AD `NTAuthCertificates`, compiling
   `*adtls.PreparedTrust` for mTLS client verification.
5. **Background renewal and zero-downtime hot-swap**: an in-process
   `CertManager` goroutine inspects `Leaf.NotAfter` and re-enrolls when
   remaining lifetime drops below `max(RenewBefore, Lifetime/3)` (default
   `RenewBefore = 30 * 24h`) with random jitter. On success, it atomically
   writes the new PEM pair to disk and swaps an `atomic.Pointer[tls.Certificate]`
   served by `tls.Config.GetCertificate` — active HTTP/2 and WebDAV commit
   streams experience zero interruption.

### 9.2 CRL revocation checking for mTLS clients (`server/ad/crl.go`)

`adtls.PreparedTrust.VerifyClient` validates chain signatures, validity
windows, CA allow/deny pins, `KeyUsageDigitalSignature`, and
`ExtKeyUsageClientAuth`, **but does not check revocation**. `server/ad` layers a
`CRLVerifier` inside `tls.Config.VerifyConnection` immediately after
`VerifyClient`:

* **CRL acquisition sources** (tried in configured order per issuing CA):
  1. **AD CS RPC (`adbind/pki`)**: `WCCESession.ListCRLs(ctx, index, false)` for
     base CRLs and `ListCRLs(ctx, index, true)` for delta CRLs.
  2. **LDAP CDP (`ldap:///CN=...,CN=CDP,CN=Public Key Services,...`)**: read via
     the authenticated `adclient` pool (`certificateRevocationList;binary` and
     `deltaRevocationList;binary`).
  3. **HTTP(S) CDP**: extracted from `cert.CRLDistributionPoints` (`http://`
     bounded `io.LimitReader` with `16 MiB` cap and `10s` timeout; SSRF-guarded
     to configured CDP hosts or explicit URLs).
  4. **Local disk CRL bundle**: PEM/DER CRL files watched by mtime/sha256.
* **Verification and O(1) lookup**:
  * Parses each CRL with `x509.ParseRevocationList`, verifies
    `crl.CheckSignatureFrom(issuerCert)`, validates `ThisUpdate <= now+skew`
    and `now-skew <= NextUpdate`, and merges Delta CRLs matching base
    `CRLNumber` (`2.5.29.20`) / `DeltaCRLIndicator` (`2.5.29.27`).
  * Compiles revoked serials into an immutable snapshot
    `map[issuerKey]map[serialKey]struct{}` stored in an `atomic.Pointer`, making
    per-handshake checks across every non-root certificate in the verified chain
    lock-free and sub-microsecond.
  * Refreshes in the background at `75%` of `(NextUpdate - ThisUpdate)` (or
    every `15m`).
  * **Fail-closed default (`RevocationMode = HardFail`)**: if a required CRL is
    missing or expired beyond `MaxStaleGrace`, client-cert handshakes are
    rejected. `SoftFail` is opt-in only and logs structured security warnings.

### 9.3 Matching mTLS client certificates to AD principals (KB5014754)

Extracting an unverified `Subject.CommonName` or `SAN:Email` from a client
certificate is vulnerable to privilege escalation when any sub-CA can issue
arbitrary subject names (CVE-2022-26923 / CVE-2022-26931, Microsoft KB5014754).
`server/ad` enforces **Strong Certificate Mapping** by default:

1. **Enterprise logon CA gate (`NTAuthCertificates`)**:
   In addition to chaining to a root in `adtls.PreparedTrust`, the leaf's
   immediate issuing CA certificate must appear in AD's
   `CN=NTAuthCertificates,CN=Public Key Services,CN=Services,CN=Configuration,...`
   (or an explicit `AllowedIssuerThumbprints` list configured via `adtls` CA
   selectors).
2. **Strong mapping precedence (`MappingPolicy = StrongOnly`, default)**:
   * **Priority 1 — `szOID_NTDS_CA_SECURITY_EXT` (`1.3.6.1.4.1.311.25.2`)**:
     AD CS embeds the user's or machine's `objectSid` directly in this ASN.1
     extension at issuance time. `server/ad` parses OID `1.3.6.1.4.1.311.25.2`
     (`szOID_NTDS_OBJECTSID` `1.3.6.1.4.1.311.25.2.1`), looks up the AD account
     by exact `objectSid`, verifies the account is enabled
     (`userAccountControl & UF_ACCOUNTDISABLE == 0`), and — if a UPN SAN
     (`1.3.6.1.4.1.311.20.2.3`) or DNS SAN is also present — verifies that it
     matches the resolved AD object (`ERR_CERT_SID_MISMATCH` otherwise).
   * **Priority 2 — Explicit AD strong bindings (`altSecurityIdentities` / `userCertificate`)**:
     For certificates issued by non-AD-CS enterprise CAs lacking OID
     `1.3.6.1.4.1.311.25.2`, queries AD for enabled user/service accounts
     matching **strong** `altSecurityIdentities` forms only:
     * `X509:<SHA1-PUKEY><hex>` (SubjectPublicKeyInfo SHA-1),
     * `X509:<SKI><hex>` (SubjectKeyIdentifier),
     * `X509:<I><issuerDN><SR><reversedSerialHex>` (Issuer + SerialNumber), or
     * Exact DER certificate match on `(userCertificate;binary=<der>)` (refusing
       ambiguous multi-account matches).
     Weak `X509:<S>` (Subject-only) and `X509:<RFC822>` forms are rejected under
     `StrongOnly`.
   * **Priority 3 — Legacy UPN / PKINIT SAN (`MappingPolicy = AllowWeakUPN`, opt-in only)**:
     Calls `adtls.ExtractCertificatePrincipals(leaf)` (which parses Microsoft
     UPN `otherName` `1.3.6.1.4.1.311.20.2.3` and Kerberos `id-pkinit-san`
     `1.3.6.1.5.2.2` **without** `ExtractClientPrincipal`'s Email/DNS/CN
     fallbacks) and resolves via `ad/directory.ResolveKerberosAccount`.
3. **Authorization integration**:
   Once mapped to the AD account, `server/ad` resolves transitive AD groups via
   `ReadTokenGroups` (§8.3), formats `Principal.Username` according to policy
   (`sAMAccountName`, `UPN`, or `DOMAIN\sAMAccountName`), and passes
   `authz.Subject{User, Groups}` to `server/dav`.

For **standalone (non-AD) `gosvn-httpd` mTLS**, `server/dav` supports
`--tls-client-ca`, optional `--tls-client-crl`, and configurable claim
extraction (`upn`, `uri`, `email`, `cn`, or `sha256` fingerprint mapped via
`authz` `[aliases]`).

---

## 10. Examination: OpenPubkey SSH (`opkssh`) and Microsoft Entra ID for HTTP(S)

### 10.1 OpenPubkey SSH (`https://github.com/openpubkey/opkssh`)

#### Assessment

`opkssh` enables keyless SSH authentication backed by standard OpenID Connect
providers (including Microsoft Entra ID, Google, GitLab, Keycloak, Authentik,
Okta/OIDC). A user runs `opkssh login` (e.g.
`opkssh login --provider="https://login.microsoftonline.com/<TENANT_ID>/v2.0,<CLIENT_ID>"`),
completes a browser OIDC flow, and `opkssh` writes a short-lived (default 24h)
SSH keypair and OpenSSH certificate (`~/.ssh/id_ecdsa-cert.pub`) whose
`openpubkey-pkt` extension embeds the IdP-signed **PK Token** (cryptographically
binding the OIDC ID Token to the user's ephemeral SSH public key).

* **Client feasibility (`gosvn` and stock `svn` over `svn+ssh://`) — Works with
  zero protocol changes.** Both `gosvn` (`rasvn/tunnel.go`) and stock `svn` /
  TortoiseSVN spawn `ssh -q -- [user@]host svnserve -t`. OpenSSH presents the
  `opkssh`-generated certificate automatically.
* **Server subtlety discovered in `openpubkey/opkssh` (`commands/verify.go`)**:
  Stock `opkssh verify` (used as `sshd`'s `AuthorizedKeysCommand`) verifies the
  PK Token and policy (`/etc/opk/providers`, `/etc/opk/auth_id`) and outputs:
  ```text
  cert-authority,principals="..." <pkt-ca-public-key>
  ```
  It does **not** emit `command="gosvnserve -t --tunnel-user=<oidc-identity>"`!
  * If each developer logs into a dedicated OS account (`alice@svn-host`), stock
    `opkssh verify` + `gosvnserve -t` works today (`gosvnserve` defaults
    `EXTERNAL` to the OS user).
  * However, standard Subversion deployments share a single `svn@svn-host` OS
    account and rely on forced commands (`--tunnel-user=...`) for `svn:author`
    attribution and per-user `authz` rules. Furthermore, `opkssh`'s default
    policy warns rather than rejects when `email_verified` is false/absent, and
    Microsoft Entra ID tokens for accounts without Exchange mailboxes may omit
    the `email` claim in favour of `upn` / `preferred_username` / `oid`
    (`opkssh/sshcert/sshcert.go:36–43`).
* **HTTP(S) applicability — Not recommended over HTTP.** `opkssh` is an SSH
  certificate transport for PK Tokens. Inventing a custom `Authorization:
  OpenPubkey` HTTP header would break stock `svn`, TortoiseSVN, and IDE clients;
  standard OAuth 2.0 `Bearer` + `Basic` token bridge (§10.2) solves HTTP(S)
  cleanly.

#### Design for `opkssh` support in `go-svn`

`go-svn` supports `opkssh` through two server integration modes (both 100%
compatible with unmodified `svn` and `gosvn` clients after `opkssh login`):

1. **Mode A (Recommended, `sshd`-backed): `gosvnserve opkssh-verify` helper**
   * Configured in `/etc/ssh/sshd_config` under `Match User svn`:
     ```sshd_config
     Match User svn
         AuthorizedKeysCommand /usr/local/bin/gosvnserve opkssh-verify --config /etc/gosvn/opkssh.json %u %t %k
         AuthorizedKeysCommandUser gosvn-auth
     ```
   * Implemented in `server/opkssh` (optional build unit importing
     `github.com/openpubkey/openpubkey/verifier` and `pktoken` — lighter than
     pulling all of `opkssh`'s CLI dependencies, `CGO_ENABLED=0`):
     1. Parses the OpenSSH certificate (`golang.org/x/crypto/ssh`), extracts the
        `openpubkey-pkt` extension, verifies the PK Token against the configured
        issuer/client-ID allowlist (e.g. Entra tenant v2.0 issuer) and checks
        that the cert's signing key matches the PK Token's `cic` public key.
     2. Extracts the canonical SVN username using strict claim rules: for Entra
        ID, requires matching `tid` and selects `upn` (or `oid` / verified
        `email` where `email_verified == true`). Rejects any principal
        containing whitespace, quotes, backslashes, NULs, or control characters
        so `authorized_keys` option injection is impossible.
     3. Extracts optional OIDC `groups` / `roles` claims (`entra:<uuid>`),
        validated against strict `[A-Za-z0-9:_.-]+` syntax.
     4. Emits a locked-down `AuthorizedKeysCommand` line:
        ```text
        cert-authority,principals="svn",command="/usr/local/bin/gosvnserve -t -r /srv/svn --tunnel-user=alice@contoso.com --tunnel-groups=entra:4f6b2c90-81a4-4c3f-9d11-0192837465ab",restrict <ca-pubkey>
        ```
   * `gosvnserve` gains `--tunnel-groups` (valid only with `-t`, just like
     `--tunnel-user`) to populate `authz.Subject.Groups` for `EXTERNAL`
     sessions!
2. **Mode B (First-class native SSHD mode, `!gosvn_no_sshd`): `server/sshd`
   (`gosvnserve --ssh` / `--listen-ssh`)**
   * Just as `gosvn-httpd` terminates HTTPS directly, `gosvnserve` can terminate
     SSH directly in-process via `server/sshd` (`golang.org/x/crypto/ssh`; see
     [design-server.md](./design-server.md) §6.7 for listener, host-key, and
     Subversion-only channel/exec hardening). No OS user accounts or system
     `sshd` are required — ideal for Linux/macOS/Windows native services and
     containers.
   * **Supported SSH authentication methods** (all produce a verified
     `server.Principal{Username, Groups}` passed directly into
     `svnproto.Server.ServeConn` as a trusted `EXTERNAL` session):
     1. **SSH public keys & OpenSSH User CA certificates** (always available
        when `!gosvn_no_sshd`): parses an `authorized_keys`-style map
        (`user=alice,groups=... <key>`) and/or `TrustedUserCAKeys` with
        `ssh.CertChecker` and Key Revocation List (KRL) checks. When
        `server/ad` is active, maps the verified SSH principal to the AD
        account and resolves transitive AD groups via `ReadTokenGroups` (§8.3).
     2. **OpenPubkey (`opkssh`) PK Token certificates** (`!gosvn_no_opkssh`):
        verifies `openpubkey-pkt` extensions in-process using `server/opkssh`,
        enforcing Entra tenant / issuer / `email_verified` rules and populating
        `Principal.Groups` with `entra:<uuid>` / `entra-role:<role>`.
     3. **Kerberos GSSAPI-over-SSH (`gssapi-with-mic`, RFC 4462)**
        (`!gosvn_no_krb5`): wires `ssh.ServerConfig.GSSAPIWithMICConfig` to
        `server.GSSAcceptor` (SPN `host/<fqdn>` from the server keytab),
        enforcing replay protection and extracting AD PAC group SIDs for
        zero-LDAP `authz`!
     4. **SSH `password` auth** (opt-in, off by default): verifies against
        `userdb` or `server/ad` (Kerberos AS + keytab service-ticket
        verification, never cleartext LDAP bind).

### 10.2 Microsoft Entra ID (OAuth 2.0 / OIDC) login for HTTP(S)

#### Assessment

Subversion's WebDAV/DeltaV protocol is non-browser RPC (`OPTIONS`, `PROPFIND`,
`REPORT`, `POST !svn/me`, `PUT`, `MERGE`). Returning `302 Found` to
`https://login.microsoftonline.com/...` fails immediately in `libsvn_ra_serf`
and `gosvn` XML parsers. Meanwhile, OAuth 2.0 ROPC (sending raw Entra passwords
in `Basic`) is deprecated by Microsoft and fails under MFA, Passkeys/FIDO2,
Conditional Access, and federated tenants.

Therefore, production-grade Entra ID support on `gosvn-httpd` requires:
1. **Native `WWW-Authenticate: Bearer` (RFC 6750)** for `gosvn` and Go library
   embedders (interactive PKCE browser login, headless Device Code login, and
   CI/CD Workload Identity Federation), **plus**
2. **A `Basic` token/PAT bridge** on `gosvn-httpd` so unmodified Apache `svn`,
   TortoiseSVN, and IDE plugins authenticate seamlessly with MFA/Conditional
   Access compliance.

#### Design for Entra ID HTTP(S) authentication and authorization

1. **Entra App Registration model**:
   * **Server API resource**: `api://<server-app-id>` exposing delegated scopes
     `svn.read` / `svn.write` (or `svn.access`) and optional App Roles
     (`SVN.Admins`, `SVN.CiMirror`) for unattended service principals. Token
     version `"accessTokenAcceptedVersion": 2` in app manifest.
   * **Public client (`gosvn`)**: native/mobile/desktop redirect URI
     `http://127.0.0.1` (RFC 8252 dynamic loopback port) + "Allow public client
     flows" enabled for RFC 8628 Device Code fallback.
2. **Client flows in `auth/oidc` (`gosvn` and `ra/radav`)**:
   * Triggered automatically on `401 WWW-Authenticate: Bearer authorization_uri="...", client_id="...", scope="..."`
     or explicitly via `gosvn auth login https://svn.example.com/repos`.
   * **Token lookup order**:
     1. Cached non-expired access token for origin (`svn.oidc` cache; silently
        refreshes via `refresh_token` when within 2 minutes of expiry).
     2. **CI / Workload Identity** (`--oidc-token-file`,
        `AZURE_FEDERATED_TOKEN_FILE`, or GitHub Actions OIDC): exchanges the
        platform JWT via `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer`
        for an Entra access token — zero static secrets in CI.
     3. **Interactive Authorization Code + PKCE (`S256`)**: when interactive and
        a local browser can open, binds `127.0.0.1:0`, opens the Entra
        authorization URL, validates `state`, and exchanges `code` +
        `code_verifier`.
     4. **Device Authorization Grant (RFC 8628)**: automatic fallback in SSH /
        headless / container terminals (`--oidc-device-code` forces it),
        displaying `verification_uri` and `user_code` via `Prompt` and polling
        with context cancellation.
3. **Stock `svn` / TortoiseSVN compatibility on `gosvn-httpd`**:
   * **Bridge 1 — JWT-as-password in HTTP `Basic`**: when `Basic` credentials
     arrive with username `oauth2`, `bearer`, `token`, or matching the token's
     `upn`, and the password is a compact JWS (`eyJ...`), `server/oidc`
     validates it identically to `Authorization: Bearer <jwt>`. Users can run
     `gosvn auth token https://svn.example.com` or
     `az account get-access-token --scope api://<app-id>/.default --query accessToken -o tsv`.
   * **Bridge 2 — Browser-minted Server PAT (`/oauth2/login`, opt-in)**:
     TortoiseSVN users who do not want 1-hour Entra access tokens expiring in
     their credential store visit `https://svn.example.com/oauth2/login` in a
     browser, complete Entra OIDC + MFA, and receive a scoped, revocable HMAC
     token (`gosvn_pat_<id>_<secret>`, configurable max lifetime e.g. `7d`–`30d`,
     stored hashed on the server) to paste once into TortoiseSVN's password
     dialog.
4. **Server verification and Entra group `authz` (`server/oidc`)**:
   * Implemented in pure Go (`crypto/rsa`, `crypto/ecdsa`, `encoding/json`,
     `net/http`) with background-cached OIDC `.well-known/openid-configuration`
     and JWKS (`kid`-triggered rate-limited refresh, max 1 refresh/minute).
   * Enforces `alg ∈ {RS256, RS384, RS512, ES256, ES384}`, exact `aud`, exact
     tenant `iss` (`https://login.microsoftonline.com/<tid>/v2.0`) and `tid`
     allowlist, `exp`/`nbf` (`60s` clock skew), and required `scp`/`roles`.
   * Populates `Principal.Groups` with `entra:<group-uuid>` from the token's
     `groups` array and `entra-role:<role>` from `roles`, feeding directly into
     `server/authz` (§8)!
   * **Group overage (`_claim_names.groups`)**: when a user belongs to >200
     Entra groups, Entra omits `groups` and emits `_claim_names: {"groups": "src1"}`.
     When configured with Graph credentials, `server/oidc` calls Microsoft Graph
     `POST /v1.0/directoryObjects/{oid}/getMemberGroups` (`securityEnabledOnly: true`)
     with in-flight coalescing and caches `(oid, uti/iat) → []groupID` in a
     bounded LRU (`TTL = 5m`, max `4096` entries); if unconfigured, overage
     is logged and fails closed for group-gated paths.

---

## 11. Configuration and CLI surface

### 11.1 Client (`servers` file, environment, `gosvn` CLI)

Reference-compatible `servers` options (`[global]` and host groups):

| Option | Values | Consumer |
|--------|--------|----------|
| `http-auth-types` | `;`-separated subset of `bearer`, `negotiate`, `digest`, `basic`, `ntlm` | `radav` |
| `ssl-client-cert-file` | path (PEM or PKCS#12) | `radav` mTLS |
| `ssl-client-cert-password` | string | `radav` mTLS / PKINIT |
| `store-ssl-client-cert-pp` | `yes`/`no` (default `yes`) | `auth` |
| `store-ssl-client-cert-pp-plaintext` | `yes`/`no`/`ask` (default `ask`) | `auth` |
| `gosvn-krb5-source` | `auto` (default), `ccache`, `sspi`, `keytab`, `pkinit`, `password` | `auth/kerberos` |
| `gosvn-krb5-pkinit-cert` | path (PEM or PKCS#12) for PKINIT | `auth/kerberos` |
| `gosvn-oidc-client-id` | public client ID override | `auth/oidc` |

Environment variables: `KRB5_CONFIG`, `KRB5CCNAME` (`FILE:`, `DIR:`, `KCM:`,
`KEYRING:`, `MEMORY:`), `KRB5_CLIENT_KTNAME`, `KRB5_KTNAME`,
`AZURE_FEDERATED_TOKEN_FILE`.

`gosvn` CLI additions:

* Global flags: `--krb5-principal user@REALM`, `--krb5-source <source>`,
  `--krb5-keytab <path>`, `--krb5-pkinit-cert <path>`, `--krb5-password-login`,
  `--oidc-device-code`, `--oidc-token-file <path>`.
* `gosvn auth login [--device-code] <URL>` — acquires and caches an OIDC token
  (or prints `opkssh login` instructions for `svn+ssh://`).
* `gosvn auth token <URL>` — prints a valid Bearer access token to stdout for
  piping into stock `svn --username oauth2 --password-from-stdin`.

### 11.2 `gosvnserve` and `conf/svnserve.conf`

`svnserve.conf` `[sasl]` and optional `[ad]`:

```ini
[general]
anon-access = none
auth-access = write
authz-db = authz
realm = CORP.EXAMPLE.COM

[sasl]
use-sasl = true
min-encryption = 128
max-encryption = 256
keytab = /etc/gosvn/svn.keytab
service-principals = svn/svn.corp.example.com@CORP.EXAMPLE.COM
```

`gosvnserve` CLI additions:

* `--keytab <path>` — server-wide default keytab for SASL `GSSAPI` and native
  SSHD `gssapi-with-mic` (`!gosvn_no_krb5`).
* `--ad-config <path>` — JSON configuration enabling `server/ad` (domain,
  keytab, LDAPS/GC policy, group cache TTLs, principal format; `!gosvn_no_ad`).
* `--ssh` / `--listen-ssh <addr>` — run native self-terminated SSHD mode
  standalone (`--ssh`) or alongside `-d` (`svn://`), with `--ssh-host-key`
  (repeatable), `--ssh-authorized-keys`, `--ssh-trusted-user-ca-keys`,
  `--ssh-krl`, `--ssh-opkssh-config`, and `--ssh-gssapi` (`!gosvn_no_sshd`).
* `--tunnel-groups <k1,k2,...>` — external group keys valid only with `-t`
  (used by `gosvnserve opkssh-verify`).
* `gosvnserve opkssh-verify --config <path> <user> <type> <cert-b64>` —
  external `sshd` `AuthorizedKeysCommand` verifier subcommand (§10.1,
  `!gosvn_no_opkssh`).
* Native OS service & config-lifecycle flags: `--service` / `--service-name`
  (Windows SCM, `!gosvn_no_osservice`), automatic `systemd` `sd_notify` +
  `LISTEN_FDS` socket activation (Linux), `launchd` foreground lifecycle
  (macOS), graceful `SIGHUP`/`ParamChange` reload, and `--check-config` /
  `--verify-config` (`--verify-timeout`, `--json`, `--strict`) preflight checks
  — shared with `gosvn-httpd` ([design-server.md](./design-server.md) §6.8,
  §7.3–§7.4).

### 11.3 `gosvn-httpd` flags and `locations.json`

`gosvn-httpd` CLI additions: `--keytab`, `--ad-config`, `--oidc-config`,
`--tls-client-ca`, `--tls-client-crl`, `--service` / `--service-name` (Windows
SCM), and `--check-config` / `--verify-config` (`--verify-timeout`, `--json`,
`--strict`) for syntax checking and live loadability verification (opening
configured repositories, parsing `^/` `authz`, validating keytab SPNs, testing
AD DC/LDAPS connectivity & resolving every `ad:...` group in `authz`, checking
CRL freshness & AD CS CA discovery without enrolling, and fetching OIDC
discovery/JWKS; see [design-server.md](./design-server.md) §7.3–§7.4).
Extended `locations.json` schema:

```json
{
  "AD": {
    "Domain": "corp.example.com",
    "Keytab": "/etc/gosvn/httpd.keytab",
    "ServicePrincipals": ["HTTP/svn.corp.example.com@CORP.EXAMPLE.COM"],
    "PrincipalFormat": "sam",
    "MTLS": {
      "Enabled": true,
      "MappingPolicy": "strong",
      "Revocation": "hard-fail"
    },
    "PKI": {
      "AutoEnroll": true,
      "Template": "WebServer",
      "DNSNames": ["svn.corp.example.com"],
      "CertFile": "/var/lib/gosvn/tls/server.crt",
      "KeyFile": "/var/lib/gosvn/tls/server.key",
      "RenewBefore": "720h"
    }
  },
  "OIDC": {
    "Issuer": "https://login.microsoftonline.com/00000000-0000-0000-0000-000000000000/v2.0",
    "Audience": "api://11111111-1111-1111-1111-111111111111",
    "PublicClientID": "22222222-2222-2222-2222-222222222222",
    "RequiredScopes": ["svn.access"],
    "AcceptBasicJWT": true
  },
  "Locations": [
    {
      "Prefix": "/svn",
      "Parent": "/srv/svn",
      "Mode": "mixed",
      "Schemes": ["negotiate", "bearer", "mtls", "basic"],
      "AuthzFile": "/srv/svn/authz"
    }
  ]
}
```

---

## 12. Test strategy

### 12.1 Unit tests (default CI, `CGO_ENABLED=0`, no network, no KDC/AD)

* **`auth` fake GSS & Bearer**: deterministic multi-leg `fakeGSSProvider` /
  `fakeGSSAcceptor` and `fakeBearerProvider` testing `radav`, `rasvn`,
  `server/dav`, and `server/svnproto` state machines without crypto overhead.
* **`auth/kerberos` in-process crypto tests**:
  * Real RFC 4120/4121/4178/4752 round trips between `auth/kerberos` client
    initiators and `auth/kerberos` server acceptors using minted tickets, test
    keytabs, and synthetic PACs (`pac.KerbValidationInfo` with primary + global +
    extra + resource SIDs).
  * `FILE:`, `DIR:`, `MEMORY:`, and mock Unix-socket `KCM:` ccache tests;
    expired-TGT fallback; weak-enctype rejection (`rc4-hmac` refused unless
    `AllowWeakCrypto`); replay rejection (`KRB_AP_ERR_REPEAT` on second AP-REQ);
    channel-binding mismatch rejection (`KERB_AP_OPTIONS_CBT`); keytab hot
    reload and `Close()` key zeroization.
  * PKINIT identity loading from PEM, encrypted PKCS#8, PKCS#12, and mock
    `crypto.Signer`.
* **`server/authz` external group suite**:
  * Table-driven and golden tests covering `[groups]` with `ad:S-1-...`,
    `ad:CORP\...`, `entra:...`, direct `@ad:...` ACLs, `~@group` negation on
    subpaths, `[:glob:...]`, `Recursive` delete/copy checks, `a.ext`
    `globalRights` correctness for users absent from `a.users`, and LRU cache
    isolation across distinct `Subject.Groups` sets.
* **`server/ad` with `adbind/ad/adtest`**:
  * Uses `adbind`'s in-process LDAP/StartTLS test server (`ad/adtest`) to test
    `CanonicalizeSpec`, `ReadTokenGroups`, `EffectiveUserGroups`
    (`1.2.840.113556.1.4.1941`), PAC fast-path vs LDAP fallback, and TTL cache
    invalidation.
  * Certificate mapping & CRL tests: synthetic Enterprise CA + `NTAuth` pool +
    leaf certs carrying OID `1.3.6.1.4.1.311.25.2` (matching SID, mismatched
    UPN, disabled account), `altSecurityIdentities` (`<SKI>`, `<SHA1-PUKEY>`,
    `<I>...<SR>...`, rejected weak `<S>`), Base + Delta CRL revocation, and
    expired-CRL `HardFail` vs `SoftFail`.
* **`auth/oidc`, `server/oidc`, and `server/opkssh`**:
  * `httptest` OIDC IdP + JWKS rotation server testing PKCE, Device Code,
    Workload JWT assertion exchange, `Basic` JWT bridge, audience/tenant
    mismatch rejection, Entra `_claim_names.groups` overage handling, and
    `opkssh` SSH certificate verification + injection-safe `AuthorizedKeysCommand`
    formatting.
* **Fuzz targets**: `FuzzNegotiateHeader`, `FuzzSASLLayerFrame`, `FuzzTLSIDLoad`,
  `FuzzNTDSCASecurityExt` (ASN.1 OID `1.3.6.1.4.1.311.25.2` parser),
  `FuzzAuthzExternalGroups`, `FuzzOPKSSHCertVerify`.

### 12.2 Integration tests (`-tags integration`)

* **Samba AD DC container (`testdata/docker/samba-ad/`)**: exercises end-to-end
  `gosvn` ↔ `gosvn-httpd` and `gosvn` ↔ `gosvnserve` against a live AD KDC +
  LDAP + PKINIT realm (reusing `gokrb5/v9` and `adbind` Samba AD fixture
  patterns), verifying PAC group `authz` on subpaths, `tokenGroups` mTLS
  authorization, and cross-compatibility with Apache `svn`, `svnserve --sasl`,
  and `mod_auth_gssapi`.
* **Windows CI job**: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64` and `arm64`
  build + unit tests, plus `sspi` loopback Negotiate/Kerberos tests on
  `windows-latest`.

---

## 13. Dependencies

Update [DESIGN.md](../DESIGN.md) §9 with the following pure-Go (`CGO_ENABLED=0`)
modules:

| Module | Used by | Why stdlib is insufficient | Isolation |
|--------|---------|----------------------------|-----------|
| `github.com/otuschhoff/gokrb5/v9` | `auth/kerberos`, `server/ad` | Pure-Go Kerberos 5, SPNEGO, RFC 4121 GSS, PKINIT, KCM/FILE/DIR/KEYRING ccaches, PAC decoding, Windows SSPI adapter | Imported only by `auth/kerberos` and `server/ad`; protocol packages use `auth` / `server` interfaces |
| `github.com/alexbrainman/sspi` (pinned via `otuschhoff/sspi` / `gokrb5/v9`) | `gokrb5/v9/gssapi/sspi` (`windows` build tag) | Win32 `secur32.dll` syscall bindings for native Windows LSA/CloudAP SSO without cgo | Compiled on `GOOS=windows` only |
| `github.com/otuschhoff/adbind/ad` | `server/ad` (and optional AD client helpers) | AD DNS SRV topology discovery, controller-pinned LDAPS/GSSAPI client pool, `tokenGroups`/`1.2.840.113556.1.4.1941`, `adtls` | Imported only by `server/ad` (and `gosvn-httpd` / `gosvnserve` when AD support is linked) |
| `github.com/otuschhoff/adbind/pki` | `server/ad/pki`, `server/ad` | AD CS `MS-WCCE`, `MS-ICPR`, and `MS-XCEP` enrollment and RPC CRL retrieval | Imported only by `server/ad/pki` |
| `software.sslmate.com/src/go-pkcs12` | `auth/tlsid` | Modern AES-256/SHA-256 and legacy PKCS#12 + encrypted PKCS#8 decoding (`x/crypto/pkcs12` is legacy-only) | Imported only by `auth/tlsid` |
| `golang.org/x/crypto/ssh` | `server/sshd` | Native pure-Go SSHv2 server for `gosvnserve --listen-ssh` | Gated by `!gosvn_no_sshd` (`golang.org/x/crypto` already in `go.mod`) |
| `github.com/openpubkey/openpubkey` | `server/opkssh` | Cryptographic verification of OpenPubkey PK Tokens (`cic` binding + OIDC JWS) | Gated by `!gosvn_no_opkssh` (§13.1) |

### 13.1 Compile-time feature tags (`gosvn_no_*`)

Every authentication and transport subsystem can be compiled out using Go build
tags following the repository's existing `gosvn_no_modernc` convention (full
matrix and example commands in [design-server.md](./design-server.md) §6.9):

* `-tags gosvn_no_krb5` — excludes `auth/kerberos`, `gokrb5/v9`, `sspi` (and
  cascades to exclude `server/ad` and `server/ad/pki`).
* `-tags gosvn_no_ad` — excludes `server/ad` / `adbind/ad` (and cascades to
  exclude `server/ad/pki`), producing an AD-free `gosvn-httpd` or `gosvnserve`
  while keeping standalone keytab Kerberos, mTLS, and OIDC.
* `-tags gosvn_no_pki` — excludes `server/ad/pki` / `adbind/pki` (`go-msrpc`)
  while keeping `server/ad` Kerberos/LDAP/HTTP+LDAP CRLs.
* `-tags gosvn_no_sshd` — excludes `server/sshd` for an SSHD-free `gosvnserve`.
* `-tags gosvn_no_opkssh` — excludes `server/opkssh` / `openpubkey`.
* `-tags gosvn_no_oidc` — excludes `auth/oidc` and `server/oidc`.
* `-tags gosvn_no_pkcs12` — excludes `go-pkcs12` (keeps stdlib PEM in `auth/tlsid`).
* `-tags gosvn_no_osservice` — excludes `systemd`/Windows SCM hooks.
* `-tags gosvn_no_syslog` — excludes direct RFC 5424/3164 syslog transport (`internal/serverlog` file and native OS sinks remain).
* `-tags gosvn_no_webui` — excludes `server/webui` read-only HTML5 repository browser from `gosvn-httpd`.

Each feature uses paired `*_enabled.go` / `*_disabled.go` wiring files in
`cmd/` so excluded dependencies are never imported, runtime flags/config for
disabled features fail fast with an explicit build-tag diagnostic, and
`--version -v` reports the compiled-in feature set.

Note that `auth/oidc` and `server/oidc` require **zero external OIDC SDKs**:
RFC 7517 JWKS, RS256/ES256 JWS verification, OAuth 2.0 PKCE (`S256`), RFC 8628
Device Code, and JWT client assertions are ~300 lines atop Go 1.26's standard
`crypto/rsa`, `crypto/ecdsa`, `crypto/sha256`, `encoding/json`, and `net/http`.

---

## 14. Security considerations

* **KB5014754 strong certificate mapping (`StrongOnly` default).** Prevents
  Certifried-class (`CVE-2022-26923`) UPN/CN spoofing by requiring
  `NTAuthCertificates` lineage plus `szOID_NTDS_CA_SECURITY_EXT` (`objectSid`)
  or explicit `altSecurityIdentities` key/serial bindings, cross-checking any
  present UPN SAN against the SID-resolved AD object.
* **KDC-spoofing prevention on password fallback.** When HTTPS `Basic` against
  AD is enabled, `server/ad` verifies a service ticket against its own keytab
  after `AS-REQ` rather than trusting an unverified TGT or cleartext LDAP bind.
* **Replay and reflection protection.** Both `server/dav` (`Negotiate`) and
  `server/svnproto` (SASL `GSSAPI`) share `gokrb5/v9/service.Cache` (bounded
  32-shard authenticator replay cache) and enforce SPN allowlists when sharing a
  host keytab.
* **TLS channel bindings (EPA).** `radav` always sends RFC 5929
  `tls-server-end-point` bindings on HTTPS; `server/dav` verifies bindings
  whenever advertised (`KERB_AP_OPTIONS_CBT`) and can require them
  unconditionally (`RequireChannelBinding = true`).
* **Fail-closed revocation and authorization.** CRL verification defaults to
  `HardFail`; `authz` parse errors, over-limit config files, and Entra group
  overages without a configured Graph resolver deny access rather than degrading
  open.
* **`AuthorizedKeysCommand` injection safety (`opkssh`).** `gosvnserve
  opkssh-verify` validates cryptographic proof-of-possession and `email_verified`
  / tenant claims before emitting `command="..."`, and strictly rejects any
  principal or group claim containing quotes, whitespace, or control bytes.
* **Zero secrets at rest or in logs, SIEM-ready audit trail.** Kerberos
  tickets/keys, `Basic` verification hashes, passphrases, and Bearer tokens are
  excluded from `slog` output, native OS logs (`journald`/Windows Event Log),
  direct RFC 5424 syslog ([design-server.md](./design-server.md) §6.10), and
  error strings; keytab and password byte slices are zeroed on `Close()` /
  after key derivation. Auth/authz security events (`auth_success`,
  `auth_failure`, `authz_denied`, `crl_revoked`, `pki_renewed`) carry
  structured, newline-sanitized attributes (`auth_method`, `principal`, `realm`,
  `repo`, `path`, `remote_ip`, `reason`).

---

## 15. Open decisions

1. **Build-tag isolation vs separate Go sub-modules for `adbind` and `openpubkey`.**
   `gosvn_no_*` build tags (§13.1) already prevent excluded features from being
   compiled or linked into binaries (e.g. `-tags gosvn_no_ad`,
   `-tags gosvn_no_pki`, `-tags gosvn_no_sshd`, `-tags gosvn_no_opkssh`).
   * *Open choice*: keep all packages in the root `go.mod` gated by
     `gosvn_no_*` tags (simplest single-module workflow, zero local `replace`
     directives) versus moving `server/ad` (+ `server/ad/pki`) and
     `server/opkssh` into separate sub-modules if `go.sum` minimalism for
     client-only library embedders is prioritized.
2. **Upstream `gokrb5/v9` raw RFC 4121 acceptor helper.**
   `spnego.KerberosMechanism` in `gokrb5/v9` currently implements
   `InitSecContext` only (`AcceptSecContext` returns unsupported), whereas all
   building blocks (`service.VerifyAPREQWithResult`, `messages.NewAPRep`,
   `gssapi.NewSecurityContext`) already exist in `gokrb5/v9`.
   * *Recommendation*: upstream `AcceptSecContext` + `MaxWrapSize` on
     `spnego.KerberosMechanism` in `otuschhoff/gokrb5/v9` so `auth/kerberos`
     stays a thin adapter.
3. **AD principal canonicalization default (`sam` vs `upn` vs `local`).**
   Existing `authz` files migrated from `mod_auth_gssapi` (`GssapiLocalName On`)
   or `svnserve --sasl` usually list bare usernames (`alice`), whereas hybrid
   AD + Entra + `opkssh` deployments benefit from `alice@corp.example.com`.
   * *Recommendation*: default standalone Kerberos to `local` (strip matching
     `DefaultRealm`) for drop-in `svnserve`/`mod_auth_gssapi` parity, and make
     `PrincipalFormat` (`local` | `sam` | `upn` | `netbios`) explicit in
     `AD` config, while `authz` `[aliases]` bridges mixed names cleanly.
4. **Server-minted PAT store for Entra HTTP `Basic` bridge.**
   Stateless AEAD/HMAC-signed short-lived tokens (zero server DB state, revocable
   via key rotation or deny-list file) vs SQLite-backed PAT table.
   * *Recommendation*: start with `AcceptBasicJWT: true` (`gosvn auth token` /
     `az account get-access-token`, zero server state) in Phase A6, and add
     stateless AEAD-wrapped short-lived tokens (`8h`–`7d`) with a compact
     revocation file if TortoiseSVN browser login (`/oauth2/login`) is enabled.

---

## 16. Phased implementation plan

| Phase | Deliverables | Acceptance |
|-------|--------------|------------|
| **A1** Core auth & authz interfaces | `auth.GSSProvider`/`BearerProvider`, `server.GSSAcceptor`/`CertAuthenticator`/`BearerAuthenticator`/`GroupResolver`, `authz.Subject` + `CheckSubject` + `ad:`/`entra:` parser & `a.ext` / `treeCacheKey` LRU | `CGO_ENABLED=0 go test ./auth/... ./server/...`; zero behaviour change when providers are nil |
| **A2** Client mTLS & `auth/tlsid` | PEM + PKCS#12 loader (`go-pkcs12`, `!gosvn_no_pkcs12`), `radav` `GetClientCertificate` + config/cache/prompt flow, fuzz target | Transport mTLS unit tests across RSA/ECDSA/Ed25519 on Linux/macOS/Windows |
| **A3** Client & standalone server Kerberos (`gokrb5/v9`) | `auth/kerberos` (`!gosvn_no_krb5`): `ccache` (`FILE`/`DIR`/`KCM`/`KEYRING`), `sspi` (Windows), `keytab`, `pkinit`, `password`; `radav` `Negotiate` + channel binding; `rasvn` + `server/svnproto` SASL `GSSAPI` (RFC 4752 layers); `server/dav` `Negotiate` + multi-SPN reloading keytab | In-process SPNEGO & SASL `GSSAPI` unit suite + Windows SSPI tests + `mod_auth_gssapi`/`svnserve` integration |
| **A4** Active Directory backend (`server/ad`) | `adbind/ad` integration (`!gosvn_no_ad`): `addns` + `adclient` session pool, PAC fast-path + `ReadTokenGroups` / `1.2.840.113556.1.4.1941` `authz` group resolution, optional HTTPS `Basic` KRB5 verifier | `ad/adtest` unit suite + Samba AD DC integration tests covering repo & subpath AD group ACLs |
| **A5** AD PKI, CRL & KB5014754 mTLS | `server/ad/pki` (`!gosvn_no_pki`) auto-enrollment & hot-swap renewal (`WCCE`/`ICPR`/`XCEP`), base + delta CRL verifier, `NTAuth` + OID `1.3.6.1.4.1.311.25.2` / `altSecurityIdentities` strong mTLS mapping | Strong/weak cert mapping, CRL `HardFail`/`SoftFail`, and hot-renewal unit + integration tests |
| **A6** Native SSHD, Entra ID HTTP(S) & `opkssh` | `server/sshd` (`!gosvn_no_sshd`: `authorized_keys`/User CA, `gssapi-with-mic`, `opkssh`, opt-in password), `auth/oidc` & `server/oidc` (`!gosvn_no_oidc`: PKCE, Device Code, Workload JWT, Entra v2.0 JWKS, `Basic` JWT bridge, Graph overage), `server/opkssh` (`!gosvn_no_opkssh`: `opkssh-verify` + `--tunnel-groups`) | In-process SSHD, mock OIDC/JWKS, and `openpubkey` SSH cert unit tests; stock `svn` + `gosvn` interop checks |
| **A7** CLI wiring, `gosvn_no_*` tag matrix & docs | Flags/configs + `*_enabled.go`/`*_disabled.go` build-tag wiring in `gosvn`, `gosvnserve`, `gosvn-httpd`; `internal/osservice` integration; updates to `DESIGN.md`, `docs/embedding.md`, `docs/troubleshooting.md`, and binary READMEs | `CGO_ENABLED=0` cross-platform build matrix (`linux`/`darwin`/`windows`, `amd64`/`arm64`) and `gosvn_no_*` tag-combination builds green |

