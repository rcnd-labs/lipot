#!/bin/bash
# 부하 장비에서 부하 하나를 실행한다. 작업 디렉토리에 lipot-load, key.env 가 있어야 한다.
#   measure.sh <URL> <항목 수> <prefill|target|target1000|max|max1000|readmax|expiring>
# Cloud Run 처럼 IAM 인증이 필요하면 ID_TOKEN_AUDIENCE 를 URL 로 준다.
set -euo pipefail
cd "$(dirname "$0")"
url=${1:?URL} keys=${2:?항목 수} scenario=${3:?부하}
duration=${DURATION:-60s}

set -a
. ./key.env
set +a
if [ -n "${ID_TOKEN_AUDIENCE:-}" ]; then
  LIPOT_LOAD_ID_TOKEN=$(curl -sf -H 'Metadata-Flavor: Google' \
    "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity?audience=$ID_TOKEN_AUDIENCE")
  export LIPOT_LOAD_ID_TOKEN
fi
ulimit -n 65536 2>/dev/null || true

# HTTP2=true 로 실행하면 HTTP/2 만 쓴다. SIZES 는 값 크기 분포, HOT 은 요청이 몰리는 정도이다.
load() { ./lipot-load --url "$url" --service perf --keys "$keys" --http2 "${HTTP2:-false}" --sizes "${SIZES:-}" --hot "${HOT:-}" "$@"; }

# target : 조회 2,000 + 갱신 350 + 생성 150 = 초당 2,500 (성능 목표의 조회 2,000, 쓰기 500)
# max    : 조회:갱신:생성 70:20:10, 제한 없음
case $scenario in
prefill) load --conns 64 --duration 10s --rate 500 ;;
target) load --prefill false --conns 100 --rate 2500 --mix 80:14:6 --duration "$duration" ;;
target1000) load --prefill false --conns 1000 --rate 2500 --mix 80:14:6 --duration "$duration" ;;
max) load --prefill false --conns 100 --mix 70:20:10 --duration "$duration" ;;
max1000) load --prefill false --conns 1000 --mix 70:20:10 --duration "$duration" ;;
readmax) load --prefill false --conns 100 --mix 1:0:0 --duration "$duration" ;; # 조회만, 제한 없음
custom) shift 3; load --prefill false "$@" ;; # 부하 옵션을 그대로 받는다
expiring) load --prefill false --conns 100 --mix 0:0:1 --ttl 60 --duration 30s ;;
*) echo "알 수 없는 부하: $scenario"; exit 2 ;;
esac
