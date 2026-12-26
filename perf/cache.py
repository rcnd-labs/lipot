#!/usr/bin/env python3
"""조회 캐시의 크기와 요청 쏠림에 따른 지속 처리량을 비교한다.  cache.py

tier.py 의 측정 함수를 쓴다. SERVER_VM, LOAD_VM 환경변수가 필요하고,
VM 은 CACHE_MB="0 256 512" 로 vm.sh deploy 해 둔다.
조합마다 페이지 캐시를 비우고 조회로 예열한 뒤, 10분 부하의 요청량을 한 단계씩 바꿔
지연 목표를 지키는 가장 큰 값을 찾는다.
"""
import os
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tier as t

ITEMS = int(os.environ.get("ITEMS", "2000000"))
RATES = [250, 500, 750, 1000, 1500, 2000, 3000, 4000, 6000]
SIZES_MB = [int(v) for v in os.environ.get("CACHE_MB", "0 256 512").split()]
PLAN = [("80:20", SIZES_MB, 750), ("95:5", SIZES_MB[::-1], 1000)]


def step(mb, hot, rate):
    r = t.run(ITEMS, rate, "600s")
    r["ok"] = r["read_ok"] and r["write_ok"] and r["achieved"] >= 0.98 * rate
    t.report("step", cache_mb=mb, hot=hot, at=time.strftime("%H:%M:%S"), **r)
    return r["ok"]


def main():
    t.report("start", items=ITEMS, at=time.strftime("%H:%M:%S"),
             host=t.ssh(t.SERVER, "nproc; free -m | awk '/Mem:/{print $2}'").split())
    if os.environ.get("PREFILL", "true") == "true":
        t.server("stop"), t.server("reset"), t.server("start cache-0")
        started = time.time()
        t.load(ITEMS, "prefill")
        t.report("prefill", seconds=round(time.time() - started), size=t.server("mem"))
    for hot, sizes, start in PLAN:
        t.HOT = hot
        for mb in sizes:
            t.server("stop"), t.server("dropcache"), t.server(f"start cache-{mb}")
            t.run(ITEMS, 0, t.WARMUP, mix="1:0:0")
            i, best = RATES.index(start), 0
            if step(mb, hot, RATES[i]):
                best = RATES[i]
                for rate in RATES[i + 1:]:
                    if not step(mb, hot, rate):
                        break
                    best = rate
            else:
                for rate in reversed(RATES[:i]):
                    if step(mb, hot, rate):
                        best = rate
                        break
            t.report("best", cache_mb=mb, hot=hot, rate=best)
            t.report("state", cache_mb=mb, hot=hot, mem=t.server("mem"), metrics=t.server("metrics"),
                     disk=t.server("diskread"))
    t.server("stop")
    t.report("end", at=time.strftime("%H:%M:%S"))


if __name__ == "__main__":
    main()
