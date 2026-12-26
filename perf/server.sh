#!/bin/bash
# 서버 장비에서 lipot 을 다룬다. 작업 디렉토리에 lipot, config/, key.env 가 있어야 한다.
#   server.sh start [설정 이름] | stop | reset | mem | reload | metrics | dropcache | diskread
set -euo pipefail
cd "$(dirname "$0")"

now_ms() {
  local ns
  ns=$(date +%s%N)
  case $ns in
  *N) perl -MTime::HiRes=time -e 'printf "%d\n", time*1000' ;; # macOS 의 date
  *) echo $((ns / 1000000)) ;;
  esac
}

case ${1:?명령} in
start)
  ulimit -n 65536 2>/dev/null || true
  from=$(now_ms)
  nohup ./lipot --configName "${2:-app}" >server.out 2>&1 </dev/null &
  echo $! >server.pid
  for _ in $(seq 1 1200); do
    if curl -sf -o /dev/null http://127.0.0.1:8080/healthz; then
      echo "기동 $(($(now_ms) - from)) ms"
      exit 0
    fi
    sleep 0.05
  done
  echo "기동 실패"; tail -20 server.out; exit 1
  ;;
stop)
  [ -f server.pid ] || exit 0
  pid=$(cat server.pid)
  kill -TERM "$pid" 2>/dev/null || true
  while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done
  rm server.pid
  ;;
reset) rm -rf data logs server.out ;;
dropcache) sync; echo 3 | sudo tee /proc/sys/vm/drop_caches >/dev/null ;; # Linux 전용
diskread) # 부팅 뒤 디스크에서 읽은 횟수와 양
  awk '$3 == "sda" { printf "disk_reads=%d disk_read_mb=%d\n", $4, $6 / 2048 }' /proc/diskstats ;;
mem)
  pid=$(cat server.pid)
  if [ -r "/proc/$pid/status" ]; then grep -E '^Vm(RSS|HWM)' "/proc/$pid/status" | tr -s ' \t' ' ' | tr '\n' ' '; echo
  else echo "RSS $(ps -o rss= -p "$pid") kB"; fi
  du -sh data logs 2>/dev/null | tr '\n' ' '; echo
  ;;
reload)
  . ./key.env
  token=$(curl -sf -X POST http://127.0.0.1:8081/v1/auth/token -H "X-Api-Key: $ADMIN_KEY" \
    -d '{"app_id":"perf","instance_id":"reload"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
  curl -sf -o /dev/null -w 'reload %{time_total}s\n' -X POST http://127.0.0.1:8081/v1/admin/reload -H "Authorization: Bearer $token"
  ;;
latency) curl -sf http://127.0.0.1:8081/metrics | grep -E '^lipot_request_duration_seconds_(bucket|count)' ;;
metrics) curl -sf http://127.0.0.1:8081/metrics | grep -E '^lipot_(entries|purge_deleted|store_errors|read_cache)' ;;
*) echo "알 수 없는 명령: $1"; exit 2 ;;
esac
