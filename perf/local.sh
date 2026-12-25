#!/bin/bash
# 로컬 Linux 컨테이너에서 읽기 설정값을 비교한다. 값끼리의 비교에만 쓰고 목표 충족 여부는 판단하지 않는다.
#   local.sh setup            실행 파일 빌드, 컨테이너 망과 볼륨 생성, 데이터 채우기
#   local.sh run <read_conns> <cache_bytes> [부하 옵션...]
#       환경변수 CACHE=<바이트> 로 조회 캐시를 켜고 TTL=<시간> 으로 보관 시간을 바꾼다. GOGC, GOMEMLIMIT, GODEBUG 는 서버에 넘긴다.
#       GODEBUG=gctrace=1 이면 부하마다 그 동안의 GC 기록을 출력한다
#       페이지 캐시에서 DB 파일을 내리고 서버를 띄운 뒤 부하를 두 번 준다(cold, second)
#   local.sh down             컨테이너, 망, 볼륨 삭제
set -euo pipefail
ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
STATE=$ROOT_DIR/perf/.state/local
NET=lipot-perf VOL=lipot-perf-data SRV=lipot-perf-server
IMAGE=${IMAGE:-debian:bookworm-slim}
KEYS=${KEYS:-500000}
SIZES=${SIZES:-40:1-256,30:257-1024,20:1025-4096,10:4097-32768}
SERVER_CPUS=${SERVER_CPUS:-2} SERVER_MEMORY=${SERVER_MEMORY:-768m}
DURATION=${DURATION:-30s}
# GODEBUG 는 서버에만 넘긴다. 환경에 남기면 docker 명령도 Go 프로그램이라 자기 GC 기록을 섞어 출력한다.
SERVER_GODEBUG=${GODEBUG:-}
unset GODEBUG
CACHE=${CACHE:-0} # 조회 캐시 크기(바이트). 0 이면 끈다
TTL=${TTL:-10m}    # 조회 캐시의 보관 시간

config() { # read_conns cache_bytes
  . "$STATE/key.env"
  (umask 077 && cat >"$STATE/app.yaml" <<YAML
app_id: lipot-perf
stage: local
console_log: false
log_base_path: ""
server: { listen: "0.0.0.0:8080", admin_listen: "127.0.0.1:8081" }
store:
  entry: { type: sqlite, sqlite: { path: /data/lipot.db, read_conns: $1, cache_bytes: $2 } }
  token: { type: sqlite, sqlite: { path: /data/lipot-token.db } }
read_cache: { enabled: $([ "$CACHE" = 0 ] && echo false || echo true), ttl: $TTL, max_bytes: $([ "$CACHE" = 0 ] && echo 1 || echo "$CACHE") }
admin:
  api_keys: [ { key_id: admin-1, key: $ADMIN_KEY } ]
services:
  - id: perf
    api_keys: [ { key_id: perf-1, key: $LIPOT_LOAD_API_KEY } ]
    max_entries: 2000000
YAML
  )
}

start() {
  docker run -d --name $SRV --network $NET --cpus "$SERVER_CPUS" --memory "$SERVER_MEMORY" --memory-swap "$SERVER_MEMORY" \
    -e GOGC="${GOGC:-100}" -e GOMEMLIMIT="${GOMEMLIMIT:-off}" -e GODEBUG="$SERVER_GODEBUG" \
    -v $VOL:/data -v "$STATE/bin/lipot:/app/lipot:ro" -v "$STATE/app.yaml:/app/config/app.yaml:ro" \
    -w /app $IMAGE /app/lipot >/dev/null
  for _ in $(seq 1 100); do
    docker exec $SRV bash -c 'exec 3<>/dev/tcp/127.0.0.1/8080' 2>/dev/null && return
    sleep 0.1
  done
  docker logs $SRV | tail -20
  exit 1
}

stop() {
  docker stop $SRV >/dev/null 2>&1 || true
  docker rm $SRV >/dev/null 2>&1 || true
}

load() {
  docker run --rm --network $NET --env-file "$STATE/key.env" -v "$STATE/bin/lipot-load:/app/lipot-load:ro" $IMAGE \
    /app/lipot-load --url http://$SRV:8080 --service perf --keys "$KEYS" --sizes "$SIZES" "$@"
}

# DB 파일을 페이지 캐시에서 내린다. (서버를 멈춘 뒤에 한다)
drop_cache() {
  docker run --rm -v $VOL:/data $IMAGE bash -c \
    'sync; for f in /data/*; do dd if="$f" iflag=nocache count=0 status=none; done; fincore /data/lipot.db'
}

case ${1:?명령} in
setup)
  mkdir -p "$STATE/bin"
  chmod 700 "$STATE"
  [ -f "$STATE/key.env" ] || (umask 077 && printf 'LIPOT_LOAD_API_KEY=%s\nADMIN_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" >"$STATE/key.env")
  arch=$(docker version --format '{{.Server.Arch}}')
  (cd "$ROOT_DIR" && for app in lipot lipot-load; do GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$STATE/bin/$app" "./cmd/$app"; done)
  docker network create $NET >/dev/null 2>&1 || true
  docker volume create $VOL >/dev/null
  stop
  config 0 0
  start
  load --conns 64 --duration 1s --rate 100
  docker exec $SRV du -sh /data
  stop
  ;;
run)
  stop
  config "${2:?read_conns}" "${3:?cache_bytes}"
  shift 3
  drop_cache | tail -1
  start
  for n in cold second; do
    echo "## $n"
    before=$(docker logs $SRV 2>&1 | grep -c '^gc ' || true)
    load --prefill false --duration "$DURATION" "$@"
    docker logs $SRV 2>&1 | grep '^gc ' | tail -n +$((before + 1)) || true
    docker exec $SRV bash -c 'exec 3<>/dev/tcp/127.0.0.1/8081; printf "GET /metrics HTTP/1.0\r\n\r\n" >&3; grep -E "^lipot_read_cache_(hits|misses)" <&3' || true
  done
  docker exec $SRV bash -c "grep -E '^Vm(HWM|RSS)' /proc/1/status"
  docker exec $SRV bash -c "cat /sys/fs/cgroup/io.stat; grep -E '^(file|anon) ' /sys/fs/cgroup/memory.stat"
  docker exec $SRV bash -c 'exec 3<>/dev/tcp/127.0.0.1/8081; printf "GET /metrics HTTP/1.0\r\n\r\n" >&3; grep ^lipot_read_cache <&3' || true
  docker stats --no-stream --format '서버 메모리 {{.MemUsage}}' $SRV
  docker inspect -f 'OOMKilled={{.State.OOMKilled}} 실행={{.State.Running}}' $SRV
  stop
  ;;
down)
  stop
  docker network rm $NET >/dev/null 2>&1 || true
  docker volume rm $VOL >/dev/null 2>&1 || true
  ;;
*) echo "알 수 없는 명령: $1"; exit 2 ;;
esac
