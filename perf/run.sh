#!/bin/bash
# Cloud Run 을 측정한다. 부하는 vm.sh 로 만든 부하 장비에서 준다.  run.sh create | run | delete
# USE_HTTP2=true run.sh create 는 컨테이너까지 HTTP/2(h2c)로 배포하고, run 은 부하도 HTTP/2 로 준다.
. "$(dirname "$0")/common.sh"

IMAGE="$REGION-docker.pkg.dev/$PROJECT/$RUN_NAME/lipot:perf"

case ${1:?create|run|delete} in
create)
  confirm "Artifact Registry 저장소, Secret $SECRET, Cloud Run 서비스 $RUN_NAME(2 vCPU, 4GiB, 인스턴스 1개 고정, 인증 필요)를 만들고 서비스 계정에 권한을 준다."
  keys
  gc artifacts repositories describe "$RUN_NAME" --location="$REGION" >/dev/null 2>&1 ||
    gc artifacts repositories create "$RUN_NAME" --repository-format=docker --location="$REGION"
  # 로그인 정보는 올린 뒤 지운다.
  gcloud auth print-access-token | docker login -u oauth2accesstoken --password-stdin "https://$REGION-docker.pkg.dev"
  docker build --platform linux/amd64 -t "$IMAGE" "$ROOT_DIR"
  docker push "$IMAGE"
  docker logout "$REGION-docker.pkg.dev"
  # 컨테이너의 파일 시스템은 메모리이므로 파일 로그를 끄고 콘솔 로그를 쓴다.
  write_config "$STATE/cloudrun.yaml" ":8080" /var/lib/lipot/data true ""
  gc secrets describe "$SECRET" >/dev/null 2>&1 || gc secrets create "$SECRET" --data-file="$STATE/cloudrun.yaml"
  gc secrets add-iam-policy-binding "$SECRET" --member="serviceAccount:$SA" --role=roles/secretmanager.secretAccessor >/dev/null
  h2flag=--no-use-http2
  [ "${USE_HTTP2:-false}" = true ] && h2flag=--use-http2
  gc run deploy "$RUN_NAME" --image="$IMAGE" --region="$REGION" --service-account="$SA" \
    --no-allow-unauthenticated --cpu=2 --memory=4Gi --no-cpu-throttling \
    --min-instances=1 --max-instances=1 --concurrency=1000 "$h2flag" \
    --set-secrets="/etc/lipot/app.yaml=$SECRET:latest" --labels=purpose=lipot-perf
  gc run services add-iam-policy-binding "$RUN_NAME" --region="$REGION" --member="serviceAccount:$SA" --role=roles/run.invoker >/dev/null
  ;;
run)
  mkdir -p "$RESULTS"
  url=$(gc run services describe "$RUN_NAME" --region="$REGION" --format='value(status.url)')
  items=${ITEMS:-100000}
  {
    echo "# Cloud Run, 항목 $items"
    for scenario in prefill target target1000 max max1000; do
      echo "## $scenario"
      gc compute ssh "$LOAD_VM" --zone="$ZONE" --quiet --command="HTTP2=${USE_HTTP2:-false} ID_TOKEN_AUDIENCE=$url ~/lipot/measure.sh $url $items $scenario"
    done
  } 2>&1 | tee "$RESULTS/cloudrun-$items-http2-${USE_HTTP2:-false}.txt"
  ;;
delete)
  confirm "Cloud Run 서비스, Artifact Registry 저장소, Secret, 서비스 계정 $RUN_NAME 을 지운다."
  gc run services delete "$RUN_NAME" --region="$REGION" --quiet
  gc artifacts repositories delete "$RUN_NAME" --location="$REGION" --quiet
  gc secrets delete "$SECRET" --quiet
  gc iam service-accounts delete "$SA" --quiet
  ;;
*) echo "알 수 없는 명령: $1"; exit 2 ;;
esac
