#!/bin/bash
# VM 두 대로 측정한다.  vm.sh create | deploy | run | readconns | delete
# readconns 는 읽기 커넥션 수(CONNS)를 값 크기 분포(SIZES)와 요청 쏠림 조건에서 비교한다.
# create 와 delete 는 리소스를 만들고 지우므로 실행할 때 확인을 받는다.
. "$(dirname "$0")/common.sh"

ssh_to() { local vm=$1; shift; gc compute ssh "$vm" --zone="$ZONE" --quiet --command="$*"; }
# 서버의 디스크. 디스크 성능의 영향을 볼 때 바꾼다. 예: SERVER_DISK_TYPE=pd-ssd SERVER_DISK_SIZE=100GB
SERVER_DISK_TYPE=${SERVER_DISK_TYPE:-pd-balanced}
SERVER_DISK_SIZE=${SERVER_DISK_SIZE:-50GB}
CONNS=${CONNS:-2 8 16}
SIZES=${SIZES:-40:1-256,30:257-1024,20:1025-4096,10:4097-32768}
server() { ssh_to "$SERVER_VM" "~/lipot/server.sh $*"; }

case ${1:?create|deploy|run|delete} in
create)
  confirm "VM 2대($SERVER_VM ${SERVER_TYPE:-e2-standard-2}, $LOAD_VM e2-standard-4, 디스크는 서버 $SERVER_DISK_TYPE $SERVER_DISK_SIZE, 부하 pd-balanced 50GB)와 서비스 계정 $RUN_NAME 을 만든다. VM 은 8시간 뒤 자동 삭제된다."
  gc iam service-accounts describe "$SA" >/dev/null 2>&1 || gc iam service-accounts create "$RUN_NAME" --display-name="lipot 성능 시험"
  for spec in "$SERVER_VM ${SERVER_TYPE:-e2-standard-2} $SERVER_DISK_TYPE $SERVER_DISK_SIZE" "$LOAD_VM e2-standard-4 pd-balanced 50GB"; do
    read -r name type disk size <<<"$spec"
    gc compute instances create "$name" --zone="$ZONE" --machine-type="$type" \
      --image-family=debian-12 --image-project=debian-cloud \
      --boot-disk-size="$size" --boot-disk-type="$disk" \
      --service-account="$SA" --labels=purpose=lipot-perf \
      --max-run-duration=8h --instance-termination-action=DELETE
  done
  ;;
deploy)
  keys
  (cd "$ROOT_DIR" && make dist >/dev/null)
  mkdir -p "$STATE/server/config" "$STATE/load"
  write_config "$STATE/server/config/app.yaml" "0.0.0.0:8080" ./data false ./logs
  write_config "$STATE/server/config/nolog.yaml" "0.0.0.0:8080" ./data false ""
  for n in $CONNS; do
    READ_CONNS=$n write_config "$STATE/server/config/app-$n.yaml" "0.0.0.0:8080" ./data false ./logs
  done
  for mb in ${CACHE_MB:-}; do
    READ_CACHE_MB=$mb write_config "$STATE/server/config/cache-$mb.yaml" "0.0.0.0:8080" ./data false ./logs
  done
  cp "$ROOT_DIR/dist/linux_amd64/lipot" "$PERF_DIR/server.sh" "$STATE/key.env" "$STATE/server/"
  cp "$ROOT_DIR/dist/linux_amd64/lipot-load" "$PERF_DIR/measure.sh" "$STATE/key.env" "$STATE/load/"
  ssh_to "$SERVER_VM" "mkdir -p -m 700 ~/lipot"
  ssh_to "$LOAD_VM" "mkdir -p -m 700 ~/lipot"
  gc compute scp --recurse --quiet --zone="$ZONE" "$STATE/server/"* "$SERVER_VM:~/lipot/"
  gc compute scp --recurse --quiet --zone="$ZONE" "$STATE/load/"* "$LOAD_VM:~/lipot/"
  ssh_to "$SERVER_VM" "chmod 700 ~/lipot/lipot ~/lipot/server.sh; chmod 600 ~/lipot/key.env"
  ssh_to "$LOAD_VM" "chmod 700 ~/lipot/lipot-load ~/lipot/measure.sh; chmod 600 ~/lipot/key.env"
  ;;
run)
  mkdir -p "$RESULTS"
  url="http://$SERVER_VM.$ZONE.c.$PROJECT.internal:8080"
  load() { echo "## $*"; ssh_to "$LOAD_VM" "~/lipot/measure.sh $url $*"; }
  for items in ${ITEMS:-100000 1000000}; do
    {
      echo "# 항목 $items"
      server stop; server reset; server start; server mem
      load "$items" prefill
      for scenario in target target1000 max max1000; do
        load "$items" "$scenario"; server mem
      done
      server stop; server start; echo "(항목을 채운 상태의 기동)"; sleep 10; server mem
      server reload
      echo "# 정리의 영향"
      load "$items" expiring
      ssh_to "$LOAD_VM" "DURATION=150s ~/lipot/measure.sh $url $items target"; server metrics
      echo "# 로그 파일을 끈 상태"
      server stop; server start nolog; load "$items" target; load "$items" max
      server stop
    } 2>&1 | tee "$RESULTS/vm-$items.txt"
  done
  ;;
readconns)
  mkdir -p "$RESULTS"
  url="http://$SERVER_VM.$ZONE.c.$PROJECT.internal:8080"
  items=${ITEMS:-3000000}
  load() { ssh_to "$LOAD_VM" "SIZES=$SIZES HOT=$1 DURATION=${DURATION:-45s} ~/lipot/measure.sh $url $items $2"; }
  {
    echo "# 항목 $items, 값 분포 $SIZES"
    if [ "${PREFILL:-true}" = true ]; then
      server stop; server reset; server start; load "" prefill
    fi
    server stop; server start; server mem; server stop
    order=$CONNS
    for round in $(seq 1 "${ROUNDS:-2}"); do
      for n in $order; do
        for hot in "" 80:20; do
          for scenario in readmax target; do
            server stop; server dropcache; server start "app-$n"
            for pass in cold second; do
              echo "## round=$round conns=$n hot=${hot:-none} $scenario $pass"
              server diskread; load "$hot" "$scenario"; server diskread; server mem
            done
          done
        done
      done
      order=$(echo $order | tr ' ' '\n' | sed '1!G;h;$!d' | tr '\n' ' ') # 순서를 뒤집어 앞뒤 영향을 줄인다
    done
    server stop
  } 2>&1 | grep -v 'SSH key' | tee "$RESULTS/vm-readconns-$items.txt"
  ;;
delete)
  confirm "VM $SERVER_VM, $LOAD_VM 과 디스크를 지운다. 서비스 계정 $RUN_NAME 은 run.sh delete 가 지운다."
  gc compute instances delete "$SERVER_VM" "$LOAD_VM" --zone="$ZONE" --quiet
  ;;
*) echo "알 수 없는 명령: $1"; exit 2 ;;
esac
