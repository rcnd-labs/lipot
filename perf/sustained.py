"""10분 지속 부하로 등급별 처리량을 확인한다.  sustained.py <micro|medium|standard2>

tier.py 를 돌린 VM 에 100만 건이 남아 있는 상태에서 시작한다. SERVER_VM, LOAD_VM 환경변수를 쓴다.
후보 요청량을 높은 값부터 내려가며 처음 지연 목표를 지킨 값에서 멈춘다.
"""
import os
import sys
import time
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tier as t

PLAN = {
    "micro": {1000000: [500, 300, 200, 100], 100000: [750, 500, 300, 200]},
    "medium": {1000000: [1000, 500], 100000: [1000, 500]},
    "standard2": {1000000: [2000, 1000, 500], 100000: [3000, 2000, 1000]},
}
name = sys.argv[1]
for items in (1000000, 100000):
    t.server("stop")
    if items == 100000:
        t.server("reset")
    t.server("start")
    if items == 100000:
        t.load(items, "prefill")
        t.server("stop"), t.server("start")
    t.run(items, 0, t.WARMUP, mix="1:0:0")
    for rate in PLAN[name][items]:
        r = t.run(items, rate, "600s")
        r["ok"] = r["read_ok"] and r["write_ok"] and r["achieved"] >= 0.98 * rate
        t.report("sustained", items=items, at=time.strftime("%H:%M:%S"), **r)
        if r["ok"]:
            break
t.server("stop")
t.report("end", tier=name)
