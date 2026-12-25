#!/usr/bin/env python3
"""VM 등급 하나의 성능을 잰다.  tier.py <등급 이름>

VM 은 vm.sh create/deploy 로 먼저 만든다. SERVER_VM, LOAD_VM 환경변수로 고른다.
데이터 크기마다 채우기 → 예열 → 요청량을 올리며 지연 목표 안의 최대 처리량 찾기
→ 제한 없는 처리량 → 만료 정리 중의 지연 순서로 잰다.
지연은 서버가 내는 히스토그램(요청을 처리한 시간, 네트워크 제외)으로 판정한다.
"""
import json
import os
import re
import subprocess
import sys
import time

PROJECT = os.environ.get("PROJECT", "rcnd-dev-project")
ZONE = os.environ.get("ZONE", "asia-northeast3-a")
SERVER = os.environ["SERVER_VM"]
LOAD = os.environ["LOAD_VM"]
URL = f"http://{SERVER}.{ZONE}.c.{PROJECT}.internal:8080"
SIZES = "40:1-256,30:257-1024,20:1025-4096,10:4097-32768"
HOT = "80:20"
MIX = "80:14:6"
READ_TARGET, WRITE_TARGET = 0.01, 0.03  # p99 목표(초)
RATES = {
    "micro": [50, 100, 200, 300, 500, 750, 1000, 1500, 2000, 3000, 4000],
    "medium": [200, 500, 1000, 2000, 3000, 4000, 6000, 8000],
    "standard2": [500, 1000, 2000, 3000, 4000, 6000, 8000, 10000, 12000],
}
STEP, WARMUP = "90s", "300s"


def ssh(vm, command, tries=3):
    for attempt in range(tries):
        r = subprocess.run(["gcloud", "compute", "ssh", vm, f"--project={PROJECT}", f"--zone={ZONE}",
                            "--quiet", f"--command={command}"], capture_output=True, text=True)
        if r.returncode == 0:
            return "\n".join(l for l in r.stdout.splitlines() if "SSH key" not in l)
        time.sleep(10)
    raise RuntimeError(f"{vm}: {command}\n{r.stdout[-1000:]}\n{r.stderr[-1000:]}")


def server(args):
    return ssh(SERVER, f"~/lipot/server.sh {args}")


def load(items, args):
    return ssh(LOAD, f"SIZES={SIZES} HOT={HOT} ~/lipot/measure.sh {URL} {items} {args}")


def histogram():
    """API 별 누적 히스토그램 {api: {상한: 건수}}"""
    out = {}
    for line in server("latency").splitlines():
        m = re.match(r'lipot_request_duration_seconds_bucket\{api="(\w+)",le="([^"]+)"\} (\d+)', line)
        if m:
            out.setdefault(m[1], {})[float(m[2].replace("+Inf", "inf"))] = int(m[3])
    return out


def delta(before, after, apis):
    total = {}
    for api in apis:
        for le, n in after.get(api, {}).items():
            total[le] = total.get(le, 0) + n - before.get(api, {}).get(le, 0)
    return total


def p99(hist):
    """구간 안에서는 고르게 있다고 보고 어림한 p99(ms)"""
    count = hist.get(float("inf"), 0)
    if not count:
        return None
    low, prev = 0.0, 0
    for le in sorted(hist):
        if hist[le] >= 0.99 * count:
            if le == float("inf"):
                return round(low * 1000, 1)
            return round((low + (le - low) * (0.99 * count - prev) / max(hist[le] - prev, 1)) * 1000, 2)
        low, prev = le, hist[le]


def within(hist, target):
    count = hist.get(float("inf"), 0)
    return count > 0 and hist.get(target, 0) >= 0.99 * count


def run(items, rate, duration, mix=MIX, extra=""):
    before = histogram()
    out = load(items, f"custom --conns 100 --mix {mix} --rate {rate} --duration {duration} {extra}")
    after = histogram()
    total = re.search(r"^합계\s+(\d+)/s", out, re.M)
    failures = {}
    for m in re.finditer(r"^(?:조회|갱신|생성)\s+성공 .*?실패 map\[([^\]]*)\]", out, re.M):
        for code, n in re.findall(r"(\S+):(\d+)", m[1]):
            failures[code] = failures.get(code, 0) + int(n)
    reads = delta(before, after, ["GetEntry"])
    writes = delta(before, after, ["PutEntry", "CreateEntry"])
    return {
        "rate": rate, "achieved": int(total[1]) if total else 0, "failures": failures,
        "read_p99_ms": p99(reads), "write_p99_ms": p99(writes),
        "read_ok": within(reads, READ_TARGET), "write_ok": within(writes, WRITE_TARGET),
    }


def report(kind, **values):
    print(json.dumps({"kind": kind, **values}, ensure_ascii=False), flush=True)


def main(tier):
    report("start", tier=tier, at=time.strftime("%H:%M:%S"),
           host=ssh(SERVER, "nproc; free -m | awk '/Mem:/{print $2}'; df -h --output=size ~ | tail -1").split())
    for items in (100000, 1000000):
        server("stop"), server("reset"), server("start")
        started = time.time()
        out = load(items, "prefill")
        fill = re.search(r"채우기 \d+건 ([\d.]+)s", out)
        report("prefill", items=items, seconds=float(fill[1]) if fill else None, wall=round(time.time() - started))
        server("stop")
        report("startup", items=items, text=server("start"))
        report("memory", items=items, when="idle", text=server("mem"))
        run(items, 0, WARMUP, mix="1:0:0")
        best, misses = 0, 0
        for rate in RATES[tier]:
            r = run(items, rate, STEP)
            r["ok"] = r["read_ok"] and r["write_ok"] and r["achieved"] >= 0.98 * rate
            report("step", items=items, **r)
            if r["ok"]:
                best, misses = rate, 0
            else:
                misses += 1
                if misses == 2:
                    break
        report("best", items=items, rate=best)
        report("memory", items=items, when="load", text=server("mem"))
        report("max", items=items, mix="read", **run(items, 0, "60s", mix="1:0:0"))
        report("max", items=items, mix="mixed", **run(items, 0, "60s"))
        # 만료 정리 : 곧 만료될 항목을 만든 뒤, 정리가 도는 동안 처리량 절반의 부하를 준다.
        half = max(best // 2, RATES[tier][0])
        run(items, half, "30s", mix="0:0:1", extra="--ttl 60")
        r = run(items, half, "150s")
        report("purge", items=items, **r, text=server("metrics"))
    server("stop")
    report("end", tier=tier, at=time.strftime("%H:%M:%S"))


if __name__ == "__main__":
    main(sys.argv[1])
