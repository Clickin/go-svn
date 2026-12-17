# Embedding go-svn

Use `client.New` for user-facing operations and `ra.Open` when an application
needs protocol-level control. Both APIs take contexts and return errors wrapping
sentinels from the `svn` package, so callers can use `errors.Is`.

## High-level client

```go
callbacks := &ra.Callbacks{
    Notify: func(event notify.Notify) {
        // Translate semantic events into logs or UI updates.
    },
}
svnClient := client.New(callbacks)
revision, err := svnClient.Checkout(ctx, repositoryURL, destination, svn.InvalidRevnum,
    wc.UpdateOptions{Depth: svn.DepthInfinity})
```

The high-level client registers local, svnserve, and DAV backends. Working-copy
methods open and close WC-NG databases internally. If an application opens a
`wc.Database` or `ra.Session` itself, it must close it.

## Credentials

Construct an `auth.Baton` from providers appropriate to the application. Avoid
embedding passwords in repository URLs. Interactive applications can provide
prompt callbacks; services should use bounded, non-interactive providers and
fail when credentials are unavailable.

For `svn://`, providers now receive Apache's `<svn://host:port> server realm`
(including port 3690 when omitted) instead of the bare server realm. Use
`auth.NewDiskProvider(filepath.Join(configDir, "auth"))` for Apache's plaintext
`svn.simple` cache. There is no fallback to unscoped entries. The realm on
returned credentials is also set to the scoped value before saving.
For compatibility, `Prompt.Simple` and `Prompt.AllowPlaintext` still receive
the **bare** server realm, unlike Apache's scoped prompts. Do not use that
argument alone as a cache key. DAV and tunnel authentication are unchanged.

## Concurrency and cancellation

Treat a repository session and writable working-copy database as operation
scoped unless a backend documents stronger concurrency guarantees. Pass one
context through the complete operation. Cancellation interrupts protocol I/O
and causes an in-progress working-copy editor to roll back its metadata
transaction.

## Notifications

Notifications are semantic rather than preformatted text. They are suitable for
progress displays, structured logs, and tests. A callback should not call back
into the same active operation, and it should return quickly.

## Private local mirrors

For a trusted, dedicated destination you can skip revision-property hooks
without installing scripts. Open the operator-selected repository with
`repos.Open`, then pass a private view directly to `ralocal.NewSession`:

```go
root := repo.URL()
dst, err := ralocal.NewSession(repo.WithRevpropHooks(false, false), root, root)
if err != nil {
    return err
}
defer dst.Close()
dst.SetUser(mirrorUser)
// Set any required destination access rules with dst.SetAuthz.
m := svnsync.Mirror{Source: src, Destination: dst}
// On a new destination call m.Init(ctx, false) once, then m.Sync(ctx).
```

`WithRevpropHooks(pre, post)` copies the view. Both flags normally default to
true: a missing pre-hook denies the change. Setting pre to false skips **even
an installed veto**. Setting post to false suppresses notification; otherwise
a post-hook failure is reported after the change has been stored. These flags
affect all revision properties, not just sync metadata. Never share this view
with a server or a shared repository registry. Opening the same URL does not
inherit the flags.

Access checks, expected-old-value checks and sync locking still apply.
`ChangeRevisionProp` now calls `ValidateWriteProp` before hooks on all views;
for example, an `svn:log` containing CR is rejected even with hooks disabled.
See Apache 1.15.0 `subversion/libsvn_repos/fs-wrap.c:378–455`.

## Pure-Go deployment

The SQLite implementation used for WC-NG is pure Go. Validate deployment with:

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go build ./...
```

No Subversion shared library or command-line executable is required at runtime.