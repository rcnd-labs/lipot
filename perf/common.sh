# perf 스크립트가 함께 쓰는 값. 이름은 모두 lipot-perf 로 시작한다.
set -euo pipefail

PROJECT=${PROJECT:?환경변수 PROJECT 에 GCP 프로젝트 ID 를 지정한다}
REGION=${REGION:-asia-northeast3}
ZONE=${ZONE:-asia-northeast3-a}
SERVER_VM=${SERVER_VM:-lipot-perf-server}
LOAD_VM=${LOAD_VM:-lipot-perf-load}
RUN_NAME=lipot-perf                 # Cloud Run 서비스, Artifact Registry 저장소, 서비스 계정
SECRET=lipot-perf-config
SA="$RUN_NAME@$PROJECT.iam.gserviceaccount.com"

PERF_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT_DIR=$(dirname "$PERF_DIR")
STATE=$PERF_DIR/.state              # 시험용 Key 와 설정 (커밋하지 않는다)
RESULTS=$PERF_DIR/results/$(date +%Y%m%d)

confirm() {
  printf '%s\n프로젝트 %s 에서 진행한다. 계속하려면 yes: ' "$1" "$PROJECT"
  read -r answer
  [ "$answer" = yes ] || { echo "중단"; exit 1; }
}

gc() { gcloud --project="$PROJECT" "$@"; }

# 시험용 Key 를 한 번 만든다. 화면에 출력하지 않는다.
keys() {
  mkdir -p "$STATE"
  chmod 700 "$STATE"
  [ -f "$STATE/key.env" ] && return
  (umask 077 && printf 'LIPOT_LOAD_API_KEY=%s\nADMIN_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" >"$STATE/key.env")
}

# 설정 파일을 만든다. $1 = 파일, $2 = listen, $3 = 데이터 디렉토리, $4 = console_log, $5 = log_base_path
# READ_CONNS 는 항목 DB 의 읽기 커넥션 수이다. (0 은 기본값 : CPU 수와 8 중 큰 값)
# READ_CACHE_MB 는 조회 캐시 크기(MiB)이다. 0 이면 끈다.
write_config() {
  # shellcheck disable=SC1091
  . "$STATE/key.env"
  (umask 077 && cat >"$1" <<YAML
app_id: lipot-perf
stage: local
console_log: $4
log_base_path: "$5"
server: { listen: "$2", admin_listen: "127.0.0.1:8081" }
store:
  entry: { type: sqlite, sqlite: { path: $3/lipot.db, read_conns: ${READ_CONNS:-0} } }
  token: { type: sqlite, sqlite: { path: $3/lipot-token.db } }
read_cache: { enabled: $([ "${READ_CACHE_MB:-0}" = 0 ] && echo false || echo true), ttl: 30m, max_bytes: $(( ${READ_CACHE_MB:-0} > 0 ? ${READ_CACHE_MB:-0} * 1048576 : 1 )) }
admin:
  api_keys: [ { key_id: admin-1, key: "$ADMIN_KEY" } ]
services:
  - id: perf
    api_keys: [ { key_id: perf-1, key: "$LIPOT_LOAD_API_KEY" } ]
    max_entries: 10000000
YAML
  )
}
