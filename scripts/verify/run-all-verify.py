#!/usr/bin/env python3
"""全量回归：串行跑所有 verify-*.py，收集 PASS/FAIL。

每个脚本自己起临时 hub + node、跑完自清，所以串行是安全的。
verify-computer / verify-notify 在 agent 会话里预期失败（受限令牌拿不到 GUI），
单独标注为 EXPECTED-FAIL，不算回归。
"""
import os
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
PROJ = os.path.dirname(os.path.dirname(HERE))  # scripts/verify -> repo 根
EXE = os.path.join(PROJ, "talon.exe")
os.chdir(HERE)

# (脚本, 参数, 是否在 agent 会话里预期失败)
SCRIPTS = [
    ("verify.py", ["--exe", EXE], False),
    ("verify-pty.py", ["--exe", EXE], False),
    ("verify-proc.py", ["--exe", EXE], False),
    ("verify-pair.py", ["--exe", EXE], False),
    ("verify-lease.py", ["--exe", EXE], False),
    ("verify-limit.py", ["--exe", EXE], False),
    ("verify-nodeid.py", ["--exe", EXE], False),
    ("verify-exec-cli.py", ["--exe", EXE], False),
    ("verify-mcp.py", ["--exe", EXE], False),
    ("verify-cdp.py", ["--exe", EXE], False),
    ("verify-computer.py", ["--exe", EXE], True),
    ("verify-notify.py", ["--exe", EXE], True),
    ("verify-linux-caps.py", [], False),
]


def run_one(name, args):
    cmd = [sys.executable, name] + args
    t0 = time.time()
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=900,
                           encoding="utf-8", errors="replace")
        out = (p.stdout or "") + (p.stderr or "")
        rc = p.returncode
    except subprocess.TimeoutExpired:
        return -9, "TIMEOUT after 900s", int(time.time() - t0)
    return rc, out, int(time.time() - t0)


results = []
for name, args, expected_fail in SCRIPTS:
    print(f"\n{'=' * 70}\n>>> {name} {' '.join(args)}\n{'=' * 70}", flush=True)
    rc, out, dur = run_one(name, args)

    # 脚本不认 --exe 时（rc=2 + 提示 unrecognized），去掉参数重试一次
    if rc == 2 and args and "unrecognized" in out.lower():
        print("[重试] 该脚本不接受 --exe，改用无参调用", flush=True)
        rc, out, dur = run_one(name, [])

    tail = "\n".join([ln for ln in out.strip().splitlines() if ln.strip()][-10:])
    print(tail, flush=True)

    if rc == 0:
        verdict = "PASS"
    elif "required: --exe" in out or "unrecognized arguments" in out:
        # 参数没给对，不是能力问题，也不是可接受的预期失败
        verdict = "PARAM-ERROR"
    elif expected_fail:
        verdict = "EXPECTED-FAIL"
    else:
        verdict = f"FAIL(rc={rc})"
    results.append((name, verdict, dur))

print("\n" + "=" * 70)
print("汇总")
print("=" * 70)
for name, verdict, dur in results:
    print(f"  {name:26} {verdict:16} {dur:4}s")

ok = sum(1 for _, v, _ in results if v == "PASS")
exp = sum(1 for _, v, _ in results if v == "EXPECTED-FAIL")
bad = [n for n, v, _ in results if v.startswith("FAIL")]
print(f"\n通过 {ok}/{len(results)}，预期失败 {exp}，真失败 {len(bad)}")
if bad:
    print("真失败：" + ", ".join(bad))
sys.exit(0 if not bad else 1)
