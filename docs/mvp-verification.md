# MVP 検証表

対象は Kasuri の MVP。下記は Linux で実行した検証と、未確認・明示的な差分を分けたものです。

| 要件 | 証跡 | 状態 |
| --- | --- | --- |
| Unix ソケット、プロキシ、再接続 | `TestRPCHalfClose`、実 OpenSSH の一時鍵接続で実行中に切断し、別接続から `after_seq` で確定応答を取得 | Linux とローカル OpenSSH を確認。macOS arm64 はクロスビルドのみ。Windows→WSL は `tui/targets.test.mjs` の引数検証のみ |
| RPC バージョン・読み取り専用差分 | `TestHelloAndDiffContract` | 非互換クライアントを拒否し、ファイル名と差分を取得。Harness は起動しない |
| 休眠復元、遅延起動、冪等送信、競合 | `TestPiLifecycle`、`TestQuiescingQueuesExactlyOneWakeUntilLeaseRelease`、`smoke_pi_loopback.py` | 模擬 Harness のアイドル回収と、実 Pi の Daemon 再起動後の履歴復元を確認 |
| 待機保護・中断 | `TestBackgroundToolKeepsSessionAwake`、`TestCancelWaitsForHarnessReceipt`、実 Pi RPC の非同期作業通知 `0 → 1 → 0` | 開始・完了を通知する作業を確認。通知を公開しない拡張は検知できない |
| SQLite と障害復旧 | `TestThreadSettingsMigrationPreservesHistory`、`TestMissingNativeHistoryIsNotRetriedAfterRestart`、`TestOrphanRecoveryValidatesProcessIdentity` | 確定履歴、再試行不可の永続化、Linux の PID 再利用誤検出防止を確認。`recoverable` 専用列は追加せず、既存のエラー項目から復元する |
| Pi / ACP アダプター | `TestPiUsageSmoke`、`TestOpenCodeV2Smoke`、`TestACPLifecycle`、両 `smoke_*_loopback.py` | 設定、実プロセスのターン、OpenCode 2 のプロセス分離・復元を確認。外部の有料モデルは使用していない |
| Codex app-server アダプター | `TestCodexLifecycle`、`TestCodexDaemonLifecycle`、`TestCodexSettingsAndRestrictions`、`TestCodexAppServerSmoke`、`TestCodexMCPRequiresThreadSessionID`、`TestBridgeUsesCodexSessionEnv` | 模擬 app-server で initialize、モデル一覧、スレッド作成・再開、応答・ツール・承認・拒否・中断・失敗、MCP token 注入と起点 ID 照合を確認。実 `codex-cli 0.177.4` は一時 HOME で無課金の initialize・model/list・thread/start と 2 セッション分離のみ確認。実モデルのターン、承認、ネイティブ復元は認証・有料のため未確認 |
| 内部 MCP、起点セッション認可、上限制御 | `TestOpenCodeMCPRequiresTokenAndMatchingNativeSession`、`TestMCPDelegationGuards`、`TestMCPListModels`、`smoke_opencode_loopback.py` | 実 OpenCode の別セッションからの登録参照不可とスキルの実行拒否を確認。異種間も親権限を継承し、昇格を拒否。OpenCode から Pi のモデル ID を取得して `read_only` で委譲し、両 Harness の実ファイル読み取りを検証。作業ディレクトリの越境は許可しない |
| Thread 間の配送承認、循環待機 | `TestDeliveryApprovalGuardsTarget`、`TestWaitThreadsRejectsTransitiveCycle` | 拒否・重複・承認待ち中の設定変更で配送しないこと、間接閉路を拒否することを確認 |
| TUI | `smoke_tui_pty.py` で F2 作成、F5 権限・モデル選択、F4 承認、応答表示、Esc 中断を確認。別の実 PTY 試験で分割ペイン・コマンド候補・複数行送信も確認。`npm test` は構文・接続先・実行状態を検証 | Linux で確認。Windows 端末の描画は未確認 |
| 性能 | ローカル Daemon 単体: アイドル RSS 11.11 MiB、保存済み1,000スレッドの一覧 7.91 ms、履歴100件再同期 1.28 ms、取得後 RSS 14.72 MiB | 旧 HTTP/SSE 版でのループバック試験では Go Daemon の観測ピークが Pi 18.10 MiB／OpenCode 16.86 MiB。子孫込みの RSS 合計は Pi 131.80 MiB／OpenCode 520.73 MiB（共有ページの重複を含み、物理メモリ総量ではない）。Linux 疑似端末の入力→出力は中央値 0.46 ms、最大 5.91 ms（20回）。WAN・Windows・実ディスプレイは未計測 |

## 再実行

```sh
go build -o kasuri ./cmd/kasuri
KASURI_TEST_PI=1 KASURI_TEST_OPENCODE=1 go test -race ./...
KASURI_TEST_CODEX=1 go test -run TestCodexAppServerSmoke -v ./internal/harness
go vet ./...
PYTHONDONTWRITEBYTECODE=1 python3 tests/smoke_pi_loopback.py ./kasuri
PYTHONDONTWRITEBYTECODE=1 python3 tests/smoke_opencode_loopback.py ./kasuri
(cd tui && npm ci && npm test)
PYTHONDONTWRITEBYTECODE=1 python3 tests/smoke_tui_pty.py ./kasuri
```

ループバック試験は一時 HOME と模擬モデルを使い、プロバイダー資格情報を読み込まないようにします。WSL 実機の確認方法は [README の起動手順](../README.md#起動)を参照してください。
