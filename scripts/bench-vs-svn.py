#!/usr/bin/env python3
"""Head-to-head wall-clock benchmark comparing gosvn (CGO_ENABLED=0) vs Apache svn.

Covers common recurring developer tasks over both file:// and svn:// transports
on a deterministic 500-file / 25-directory / 50-revision repository.
"""

from __future__ import annotations

import argparse
import os
import shutil
import socket
import statistics
import subprocess
import sys
import tempfile
import time


def reserve_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def wait_port(port: int, timeout: float = 5.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.2):
                return
        except OSError:
            time.sleep(0.05)
    raise RuntimeError(f"svnserve did not listen on 127.0.0.1:{port}")


def bench(cmd: list[str], cwd: str | None = None, runs: int = 5) -> float:
    times: list[float] = []
    for _ in range(runs):
        t0 = time.perf_counter()
        subprocess.run(cmd, cwd=cwd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
        times.append((time.perf_counter() - t0) * 1000.0)
    return statistics.median(times)


PROFILES: dict[str, tuple[int, int, int, int]] = {
    # (dirs, files_per_dir, revs, modified_files)
    "small": (25, 20, 50, 25),       # 500 files, 50 revs
    "medium": (100, 50, 100, 100),   # 5,000 files, 100 revs
    "large": (200, 100, 200, 200),   # 20,000 files, 200 revs
}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", choices=sorted(PROFILES), default="small", help="repo scale profile (default: small)")
    parser.add_argument("--dirs", type=int, default=None, help="override directory count")
    parser.add_argument("--files-per-dir", type=int, default=None, help="override files per directory")
    parser.add_argument("--revs", type=int, default=None, help="override total revision count")
    parser.add_argument("--modified", type=int, default=None, help="override modified file count")
    parser.add_argument("--runs", type=int, default=5, help="repetitions per read-only task (default: 5)")
    parser.add_argument("--co-runs", type=int, default=3, help="repetitions for checkout/export tasks (default: 3)")
    parser.add_argument("--svn", default=shutil.which("svn"), help="path to reference svn binary")
    parser.add_argument("--svnadmin", default=shutil.which("svnadmin"), help="path to reference svnadmin binary")
    parser.add_argument("--svnserve", default=shutil.which("svnserve"), help="path to reference svnserve binary")
    args = parser.parse_args()

    p_dirs, p_fpd, p_revs, p_mod = PROFILES[args.profile]
    num_dirs = args.dirs or p_dirs
    files_per_dir = args.files_per_dir or p_fpd
    num_revs = args.revs or p_revs
    num_mod = min(args.modified or p_mod, num_dirs * files_per_dir)
    total_files = num_dirs * files_per_dir

    if not args.svn or not args.svnadmin:
        print("error: svn and svnadmin must be installed and on PATH", file=sys.stderr)
        return 1

    svn_ver = subprocess.check_output([args.svn, "--version", "--quiet"], text=True).strip()
    root = tempfile.mkdtemp(prefix="gosvn-bench-")
    svnserve_proc = None
    httpd_proc = None
    try:
        gosvn = os.path.join(root, "gosvn")
        gosvn_httpd = os.path.join(root, "gosvn-httpd")
        subprocess.run(
            ["go", "build", "-o", gosvn, "./cmd/gosvn"],
            check=True,
            env={**os.environ, "CGO_ENABLED": "0"},
        )
        subprocess.run(
            ["go", "build", "-o", gosvn_httpd, "./cmd/gosvn-httpd"],
            check=True,
            env={**os.environ, "CGO_ENABLED": "0"},
        )

        repos_root = os.path.join(root, "repos")
        os.makedirs(repos_root)
        repo = os.path.join(repos_root, "bench")
        subprocess.run([args.svnadmin, "create", repo], check=True)
        with open(os.path.join(repo, "conf", "svnserve.conf"), "w") as fh:
            fh.write("[general]\nanon-access = write\nauth-access = write\n")
        file_url = "file://" + repo

        # Seed total_files across num_dirs (~2 KiB each) + num_revs revisions.
        # Disable Apache svn's timestamp sleep during fixture seeding only (never during timed runs).
        seed_env = {**os.environ, "SVN_I_LOVE_CORRUPTED_WORKING_COPIES_SO_DISABLE_SLEEP_FOR_TIMESTAMPS": "yes"}
        seed_wc = os.path.join(root, "seed")
        subprocess.run([args.svn, "co", "-q", file_url, seed_wc], check=True, env=seed_env)
        for d in range(num_dirs):
            dp = os.path.join(seed_wc, f"dir{d:03d}")
            os.makedirs(dp)
            for f in range(files_per_dir):
                with open(os.path.join(dp, f"file{f:03d}.txt"), "w") as fh:
                    fh.write(f"dir={d} file={f}\n" + ("the quick brown fox jumps over the lazy dog\n" * 45))
        subprocess.run([args.svn, "add", "-q"] + [os.path.join(seed_wc, f"dir{d:03d}") for d in range(num_dirs)], check=True, env=seed_env)
        subprocess.run([args.svn, "ci", "-q", seed_wc, "-m", f"initial {total_files} files"], check=True, env=seed_env)
        for r in range(2, num_revs + 1):
            target = os.path.join(seed_wc, f"dir{r % num_dirs:03d}", f"file{r % files_per_dir:03d}.txt")
            with open(target, "a") as fh:
                fh.write(f"rev {r}\n")
            subprocess.run([args.svn, "ci", "-q", seed_wc, "-m", f"commit {r}"], check=True, env=seed_env)

        results: list[tuple[str, float, float]] = []

        # file:// benchmarks
        co_times: dict[str, float] = {}
        for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
            ts = []
            for i in range(args.co_runs):
                dst = os.path.join(root, f"co-{label}-{i}")
                t0 = time.perf_counter()
                subprocess.run([binpath, "co", "-q", file_url, dst], check=True)
                ts.append((time.perf_counter() - t0) * 1000.0)
            co_times[label] = statistics.median(ts)
        results.append((f"checkout ({total_files} files, file://)*", co_times["svn"], co_times["gosvn"]))

        wc_svn = os.path.join(root, "co-svn-0")
        wc_go = os.path.join(root, "co-gosvn-0")

        results.append((f"status (clean, {total_files} files)",
                        bench([args.svn, "st"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "st"], cwd=wc_go, runs=args.runs)))
        results.append((f"info -R ({total_files} files)",
                        bench([args.svn, "info", "-R"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "info", "-R"], cwd=wc_go, runs=args.runs)))
        results.append((f"log -l {num_revs} (file://)",
                        bench([args.svn, "log", "-l", str(num_revs), file_url], runs=args.runs),
                        bench([gosvn, "log", "-l", str(num_revs), file_url], runs=args.runs)))

        exp_times: dict[str, float] = {}
        for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
            ts = []
            for i in range(args.co_runs):
                dst = os.path.join(root, f"exp-{label}-{i}")
                t0 = time.perf_counter()
                subprocess.run([binpath, "export", "-q", file_url, dst], check=True)
                ts.append((time.perf_counter() - t0) * 1000.0)
            exp_times[label] = statistics.median(ts)
        results.append((f"export ({total_files} files, file://)", exp_times["svn"], exp_times["gosvn"]))

        for wcdir in (wc_svn, wc_go):
            for i in range(num_mod):
                d, f = i % num_dirs, (i // num_dirs) % files_per_dir
                with open(os.path.join(wcdir, f"dir{d:03d}", f"file{f:03d}.txt"), "a") as fh:
                    fh.write("local modification\n")

        results.append((f"status ({num_mod} modified / {total_files} files)",
                        bench([args.svn, "st"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "st"], cwd=wc_go, runs=args.runs)))
        results.append((f"diff ({num_mod} modified files)",
                        bench([args.svn, "diff"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "diff"], cwd=wc_go, runs=args.runs)))

        ci_times: dict[str, float] = {}
        up_times: dict[str, float] = {}
        for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
            r_copy = os.path.join(root, f"repo-{label}")
            shutil.copytree(repo, r_copy)
            u_copy = "file://" + r_copy
            w1 = os.path.join(root, f"w1-{label}")
            w2 = os.path.join(root, f"w2-{label}")
            # Check out with the client under test so each client commits/updates
            # its own native WC mtime cache (matching the status/diff lanes).
            subprocess.run([binpath, "co", "-q", u_copy, w1], check=True)
            subprocess.run([binpath, "co", "-q", u_copy, w2], check=True)
            for i in range(num_mod):
                d, f = i % num_dirs, ((i // num_dirs) + 1) % files_per_dir
                with open(os.path.join(w1, f"dir{d:03d}", f"file{f:03d}.txt"), "a") as fh:
                    fh.write("commit change\n")
            t0 = time.perf_counter()
            subprocess.run([binpath, "ci", "-q", w1, "-m", f"bench {num_mod}"], check=True)
            ci_times[label] = (time.perf_counter() - t0) * 1000.0
            t0 = time.perf_counter()
            subprocess.run([binpath, "up", "-q", w2], check=True)
            up_times[label] = (time.perf_counter() - t0) * 1000.0
        results.append((f"commit ({num_mod} modified, file://)*", ci_times["svn"], ci_times["gosvn"]))
        results.append((f"update ({num_mod} modified, file://)*", up_times["svn"], up_times["gosvn"]))

        # svn:// benchmarks against reference svnserve
        if args.svnserve:
            port = reserve_port()
            svnserve_proc = subprocess.Popen(
                [args.svnserve, "-d", "--foreground", "--listen-host", "127.0.0.1", "--listen-port", str(port), "-r", repos_root],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            wait_port(port)
            svn_url = f"svn://127.0.0.1:{port}/bench"
            results.append((f"log -l {num_revs} (svn://)",
                            bench([args.svn, "log", "-l", str(num_revs), svn_url], runs=args.runs),
                            bench([gosvn, "log", "-l", str(num_revs), svn_url], runs=args.runs)))
            co_svn_times: dict[str, float] = {}
            for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
                ts = []
                for i in range(args.co_runs):
                    dst = os.path.join(root, f"cosvn-{label}-{i}")
                    t0 = time.perf_counter()
                    subprocess.run([binpath, "co", "-q", svn_url, dst], check=True)
                    ts.append((time.perf_counter() - t0) * 1000.0)
                co_svn_times[label] = statistics.median(ts)
            results.append((f"checkout ({total_files} files, svn://)*", co_svn_times["svn"], co_svn_times["gosvn"]))
            results.append((f"export ({total_files} files, svn://)",
                            bench([args.svn, "export", "-q", "--force", svn_url, os.path.join(root, "expsvn-svn")], runs=args.co_runs),
                            bench([gosvn, "export", "-q", "--force", svn_url, os.path.join(root, "expsvn-go")], runs=args.co_runs)))

        # http:// benchmarks against gosvn-httpd (tests both Apache svn and gosvn/radav against gosvn-httpd)
        http_port = reserve_port()
        httpd_proc = subprocess.Popen(
            [gosvn_httpd, "--listen", f"127.0.0.1:{http_port}", "--parent-path", repos_root],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        wait_port(http_port)
        http_url = f"http://127.0.0.1:{http_port}/bench"
        results.append((f"log -l {num_revs} (http:// gosvn-httpd)",
                        bench([args.svn, "log", "-l", str(num_revs), http_url], runs=args.runs),
                        bench([gosvn, "log", "-l", str(num_revs), http_url], runs=args.runs)))
        co_http_times: dict[str, float] = {}
        for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
            ts = []
            for i in range(args.co_runs):
                dst = os.path.join(root, f"cohttp-{label}-{i}")
                t0 = time.perf_counter()
                subprocess.run([binpath, "co", "-q", http_url, dst], check=True)
                ts.append((time.perf_counter() - t0) * 1000.0)
            co_http_times[label] = statistics.median(ts)
        results.append((f"checkout ({total_files} files, http://)*", co_http_times["svn"], co_http_times["gosvn"]))
        results.append((f"export ({total_files} files, http://)",
                        bench([args.svn, "export", "-q", "--force", http_url, os.path.join(root, "exphttp-svn")], runs=args.co_runs),
                        bench([gosvn, "export", "-q", "--force", http_url, os.path.join(root, "exphttp-go")], runs=args.co_runs)))

        print(f"Reference Apache Subversion: {svn_ver} (profile={args.profile}, files={total_files}, revs={num_revs})")
        print(f"| {'Task':<38} | {'Apache svn (ms)':>15} | {'gosvn (ms)':>10} | {'Ratio (gosvn/svn)':>17} |")
        print(f"| {'-' * 38} | {'-' * 14}: | {'-' * 9}: | {'-' * 16}: |")
        for task, t_svn, t_go in results:
            ratio = t_go / t_svn if t_svn > 0 else 0.0
            print(f"| {task:<38} | {t_svn:15.1f} | {t_go:10.1f} | {ratio:16.2f}x |")
        return 0
    finally:
        for proc in (svnserve_proc, httpd_proc):
            if proc is not None:
                proc.terminate()
                try:
                    proc.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    proc.kill()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
