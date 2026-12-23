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


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runs", type=int, default=5, help="repetitions per read-only task (default: 5)")
    parser.add_argument("--svn", default=shutil.which("svn"), help="path to reference svn binary")
    parser.add_argument("--svnadmin", default=shutil.which("svnadmin"), help="path to reference svnadmin binary")
    parser.add_argument("--svnserve", default=shutil.which("svnserve"), help="path to reference svnserve binary")
    args = parser.parse_args()

    if not args.svn or not args.svnadmin:
        print("error: svn and svnadmin must be installed and on PATH", file=sys.stderr)
        return 1

    svn_ver = subprocess.check_output([args.svn, "--version", "--quiet"], text=True).strip()
    root = tempfile.mkdtemp(prefix="gosvn-bench-")
    svnserve_proc = None
    try:
        gosvn = os.path.join(root, "gosvn")
        subprocess.run(
            ["go", "build", "-o", gosvn, "./cmd/gosvn"],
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

        # Seed 500 files across 25 directories (~2 KiB each) + 50 revisions.
        seed_wc = os.path.join(root, "seed")
        subprocess.run([args.svn, "co", "-q", file_url, seed_wc], check=True)
        for d in range(25):
            dp = os.path.join(seed_wc, f"dir{d:02d}")
            os.makedirs(dp)
            for f in range(20):
                with open(os.path.join(dp, f"file{f:02d}.txt"), "w") as fh:
                    fh.write(f"dir={d} file={f}\n" + ("the quick brown fox jumps over the lazy dog\n" * 45))
        subprocess.run([args.svn, "add", "-q"] + [os.path.join(seed_wc, f"dir{d:02d}") for d in range(25)], check=True)
        subprocess.run([args.svn, "ci", "-q", seed_wc, "-m", "initial 500 files"], check=True)
        for r in range(2, 51):
            target = os.path.join(seed_wc, f"dir{r % 25:02d}", f"file{r % 20:02d}.txt")
            with open(target, "a") as fh:
                fh.write(f"rev {r}\n")
            subprocess.run([args.svn, "ci", "-q", seed_wc, "-m", f"commit {r}"], check=True)

        results: list[tuple[str, float, float]] = []

        # file:// benchmarks
        co_times: dict[str, float] = {}
        for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
            ts = []
            for i in range(3):
                dst = os.path.join(root, f"co-{label}-{i}")
                t0 = time.perf_counter()
                subprocess.run([binpath, "co", "-q", file_url, dst], check=True)
                ts.append((time.perf_counter() - t0) * 1000.0)
            co_times[label] = statistics.median(ts)
        results.append(("checkout (500 files, file://)*", co_times["svn"], co_times["gosvn"]))

        wc_svn = os.path.join(root, "co-svn-0")
        wc_go = os.path.join(root, "co-gosvn-0")

        results.append(("status (clean, 500 files)",
                        bench([args.svn, "st"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "st"], cwd=wc_go, runs=args.runs)))
        results.append(("info -R (500 files)",
                        bench([args.svn, "info", "-R"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "info", "-R"], cwd=wc_go, runs=args.runs)))
        results.append(("log -l 50 (file://)",
                        bench([args.svn, "log", "-l", "50", file_url], runs=args.runs),
                        bench([gosvn, "log", "-l", "50", file_url], runs=args.runs)))

        exp_times: dict[str, float] = {}
        for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
            ts = []
            for i in range(3):
                dst = os.path.join(root, f"exp-{label}-{i}")
                t0 = time.perf_counter()
                subprocess.run([binpath, "export", "-q", file_url, dst], check=True)
                ts.append((time.perf_counter() - t0) * 1000.0)
            exp_times[label] = statistics.median(ts)
        results.append(("export (500 files, file://)", exp_times["svn"], exp_times["gosvn"]))

        for wcdir in (wc_svn, wc_go):
            for d in range(25):
                with open(os.path.join(wcdir, f"dir{d:02d}", "file00.txt"), "a") as fh:
                    fh.write("local modification\n")

        results.append(("status (25 modified / 500 files)",
                        bench([args.svn, "st"], cwd=wc_svn, runs=args.runs),
                        bench([gosvn, "st"], cwd=wc_go, runs=args.runs)))
        results.append(("diff (25 modified files)",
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
            subprocess.run([args.svn, "co", "-q", u_copy, w1], check=True)
            subprocess.run([args.svn, "co", "-q", u_copy, w2], check=True)
            for d in range(25):
                with open(os.path.join(w1, f"dir{d:02d}", "file01.txt"), "a") as fh:
                    fh.write("commit change\n")
            t0 = time.perf_counter()
            subprocess.run([binpath, "ci", "-q", w1, "-m", "bench 25"], check=True)
            ci_times[label] = (time.perf_counter() - t0) * 1000.0
            t0 = time.perf_counter()
            subprocess.run([binpath, "up", "-q", w2], check=True)
            up_times[label] = (time.perf_counter() - t0) * 1000.0
        results.append(("commit (25 modified files, file://)*", ci_times["svn"], ci_times["gosvn"]))
        results.append(("update (25 modified files, file://)*", up_times["svn"], up_times["gosvn"]))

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
            results.append(("log -l 50 (svn://)",
                            bench([args.svn, "log", "-l", "50", svn_url], runs=args.runs),
                            bench([gosvn, "log", "-l", "50", svn_url], runs=args.runs)))
            co_svn_times: dict[str, float] = {}
            for label, binpath in [("svn", args.svn), ("gosvn", gosvn)]:
                ts = []
                for i in range(3):
                    dst = os.path.join(root, f"cosvn-{label}-{i}")
                    t0 = time.perf_counter()
                    subprocess.run([binpath, "co", "-q", svn_url, dst], check=True)
                    ts.append((time.perf_counter() - t0) * 1000.0)
                co_svn_times[label] = statistics.median(ts)
            results.append(("checkout (500 files, svn://)*", co_svn_times["svn"], co_svn_times["gosvn"]))
            results.append(("export (500 files, svn://)",
                            bench([args.svn, "export", "-q", "--force", svn_url, os.path.join(root, "expsvn-svn")], runs=3),
                            bench([gosvn, "export", "-q", "--force", svn_url, os.path.join(root, "expsvn-go")], runs=3)))

        print(f"Reference Apache Subversion: {svn_ver}")
        print(f"| {'Task':<38} | {'Apache svn (ms)':>15} | {'gosvn (ms)':>10} | {'Ratio (gosvn/svn)':>17} |")
        print(f"| {'-' * 38} | {'-' * 14}: | {'-' * 9}: | {'-' * 16}: |")
        for task, t_svn, t_go in results:
            ratio = t_go / t_svn if t_svn > 0 else 0.0
            print(f"| {task:<38} | {t_svn:15.1f} | {t_go:10.1f} | {ratio:16.2f}x |")
        return 0
    finally:
        if svnserve_proc is not None:
            svnserve_proc.terminate()
            try:
                svnserve_proc.wait(timeout=3)
            except subprocess.TimeoutExpired:
                svnserve_proc.kill()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
