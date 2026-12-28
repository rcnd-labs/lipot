# 백업과 복원

lipot 의 데이터는 sqlite 파일 두 개로 구성된다. 경로는 설정의 `store.entry.sqlite.path`, `store.token.sqlite.path` 이다.

| 파일 | 내용 | 참고 |
|---|---|---|
| Entry DB | 저장된 Key-Value 항목 | 유실되면 되돌릴 수 없음, **백업필요** |
| Token DB | 발급한 Token | 유실 시 클라이언트가 Token 을 다시 발급받으면 됨 |

TTL 없이 저장한 항목이 있다면 Entry DB 의 백업이 필수이다.

## 백업 (서버를 멈추지 않음)

`sqlite3` 명령의 `.backup` 을 쓴다. DB 파일은 lipot 실행 계정만 읽을 수 있으므로 **아래의 백업·복원 명령은 root 권한으로 실행**한다. (`sudo -i`)

```sh
install -d -m 700 /backup   # 백업을 둘 디렉토리를 먼저 만든다
umask 077   # 백업 파일을 소유자만 읽게 만든다
sqlite3 /var/lib/lipot/lipot.db ".backup '/backup/lipot-$(date +%Y%m%d-%H%M%S).db'"
```

- **실행 중인 DB 파일을 `cp` 로 복사 금지.** 최근 쓰기는 `-wal` 파일에 있어, 복사본이 빠지거나 깨질 수 있음.
- 백업에는 백업을 마친 시점까지 반영된 내용이 담김. 그 뒤의 쓰기는 다음 백업에 담김.
- 쓰기가 계속 많으면 `.backup` 이 처음부터 다시 읽어 오래 걸릴 수 있다. 그때는 `VACUUM INTO` 를 쓴다. (`sqlite3 lipot.db "VACUUM INTO '/backup/lipot.db'"`)
- 백업에는 저장한 값이 암호화 없이 들어 있음. Token DB 를 백업하면 Token 원문도 들어 있으므로, 백업 파일의 권한과 보관 장소를 원본과 같게 관리해야 함.

백업 뒤에는 읽을 수 있는지 확인.

```sh
sqlite3 /backup/lipot-....db 'PRAGMA integrity_check'   # ok
```

## 복원

1. lipot 서비스 종료.
2. 항목 DB 와 `-wal`, `-shm` 파일을 다른 곳으로 옮김. (바로 삭제하지 않는 것을 추천)
3. 백업 파일을 항목 DB 경로에 복사.
4. 소유자를 lipot 실행 계정으로, 권한을 `0600` 으로 변경.
5. lipot 을 시작하고 `/healthz` 와 항목 조회를 확인.

```sh
systemctl stop lipot
mkdir -p /var/lib/lipot/before-restore
mv /var/lib/lipot/lipot.db* /var/lib/lipot/before-restore/
install -m 600 -o lipot -g lipot /backup/lipot-....db /var/lib/lipot/lipot.db
systemctl start lipot
```

## 복원한 뒤 주의

- 백업 뒤에 저장·갱신·삭제한 내용은 사라지고. 삭제했던 항목이 다시 보일 수 있음.
- **버전 번호가 되돌아간다.** 클라이언트가 오래 가진 버전으로 갱신하면 다른 내용을 덮어쓸 수 있으므로, 갱신하기 전에 다시 조회하게 한다.
