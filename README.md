<img src="assets/icon.svg" width="64" height="64" alt="">

# kasuri

Pi、Codex App Server、ACP 対応エージェント（標準は OpenCode 2）のセッションをホストごとに管理するローカル Agent Multiplexer です。

## 起動

Daemon は Linux/macOS 用です。Go 1.26 以上でビルドし、利用する Harness をあらかじめインストール・認証してください。TUI を使う端末には Node.js 24 以上が必要です。

```sh
go build -o kasuri ./cmd/kasuri
export KASURI_BIN="$PWD/kasuri"
cd tui
npm ci
npm start
```

TUI で接続先が `online` になったら、`F2` で Harness を選び、接続先の作業ディレクトリを入力します。`F3` はスレッド一覧、`F4` は承認・質問への応答、`F5` はモデル・推論・権限設定、`F6` はツール出力の詳細です。実行中に入力欄が空なら `Esc` で中断できます。入力欄の上に現在の宛先・モデルと、受付・実行・完了・失敗の状態を表示します。接続できないときは画面上部に理由を表示します。`/new pi /absolute/project/path`、`/new opencode /absolute/project/path`、または `/new codex /absolute/project/path` を入力してスレッドを作成し、そのままプロンプトを送信します。`Ctrl+↑`/`Ctrl+↓` で選択、入力欄が空のとき `Tab` でホスト切り替え、`/` でコマンド候補、`Shift+Enter` でプロンプトを改行、`PgUp`/`PgDn` でキャッシュ済み履歴をスクロール、`/split` で選択中の会話を右ペインに固定できます。`/cancel` で実行中断、`/diff` で Git 差分を表示します。`/tools` でツール呼び出しと結果に絞り込み、`/usage` で利用量、`/models` でモデル候補を表示します。`/settings model|reasoning|permission VALUE` で次回起動時の設定を変更できます。確認は `/yes` または `/no`、入力・選択は `/answer TEXT` で回答します。`!` で始まる入力はシェルコマンドを実行し（例: `!git status`）、既存の `/review` は異なる権限コンテキストへの配送承認を表示します。

### 明示コマンドとスキル

TUI の入力先頭で使う明示操作は、既存のプロンプトと区別して Daemon の `run.command` に送ります。通常の `run.send` や MCP からのメッセージ本文はコマンドとして解釈しません。未知・未対応のコマンドや利用できないスキルは通常プロンプトへフォールバックせず、明確なエラーになります。

- `//review` — Codex スレッドで未コミット変更をインラインにレビューします（Codex App Server `review/start`、`target.type=uncommittedChanges`、`delivery=inline`）。引数は受け付けません。
- `//compact [指示]` — Pi スレッドの会話コンテキストを手動で圧縮します（Pi RPC `compact`）。完了は `turn_completed`、失敗・中断は `turn_failed` として履歴とステータスに反映されます。任意の指示は `customInstructions` として渡します。
- `$name` / `$name 引数` — Pi または Codex のスキルを明示的に呼び出します。Pi は `get_commands` で `source=skill` のコマンドを確認してから `/skill:name`（と引数）を送ります。Codex は `skills/list` から有効なスキルの名前とパスを解決し、`turn/start` に `type=skill` の入力と引数のテキストを送ります。

通常の文章、金額（例: `$100`）、先頭以外の `$` を含むコード、`//` の直後に空白があるコメント、既存の `/...` コマンドや `!` シェル実行は従来どおりです。`$name` として解釈するのは先頭が小文字のスキル名で、名前の直後が空白または入力末尾のときだけです。

SSH は接続先、WSL はディストリビューション内の PATH に `kasuri` を置きます。作業ディレクトリも接続先のパスを指定します。Windows 側で TUI を起動する場合は `--wsl DISTRO` または `--ssh HOST` を指定してください。WSL 実機確認では Windows の PowerShell から `wsl.exe -d Ubuntu -- kasuri proxy` を起動し、下記と同じ JSON-RPC を送信します。その後 TUI の `--wsl Ubuntu` で実行中に切断・再起動し、同じスレッドの確定履歴が表示されることを確認してください。

```sh
npm start -- --ssh my-host --wsl Ubuntu
```

`kasuri proxy` は必要に応じて Daemon を起動します。Daemon のデータは `${XDG_CONFIG_HOME:-$HOME/.config}/kasuri` に置かれます。`KASURI_HOME` で変更する場合は、所有ユーザーのみがアクセスできる `0700` のディレクトリを指定してください。Daemon は Unix ソケットのみで受け付けます。Kasuri は OpenCode 用の HTTP サーバーを起動しません。

## ACP プロファイル

`/new opencode /absolute/project/path` は引き続き使えます。Daemon がスレッドごとに `opencode acp` を起動し、標準入出力で ACP v1 を話します。既存のネイティブ ID は `session/load` に渡します。履歴がない場合や再開非対応の場合は別セッションに黙って切り替えません。Pi は従来の RPC のままです。

追加のエージェントは **Daemon を起動するホスト** で設定します。例（`my-agent` は実際のコマンドに置き換えます）:

```sh
export KASURI_ACP_PROFILES='{"local":{"command":"my-agent","args":["acp"],"mcp":false}}'
kasuri daemon
```

起動後に F2 または `/new local /absolute/project/path` で選択します。名前は英数字・ハイフン・アンダースコアで、`pi`、`opencode`、`codex` は予約済みです。実行ファイルと引数はシェルを介さず渡します。追加プロファイルの内部 MCP は既定で無効です。`mcp:true` はセッション固有のトークンを渡すので信頼できるエージェントだけに指定してください。追加プロファイルは `default` のみで、`read_only` や `no_tools` の委譲先にはできません。モデル・推論の選択はエージェントが提供する設定に依存します。`/models` は候補取得のため一時的に ACP セッションを起動します。

## Codex App Server

`/new codex /absolute/project/path` は、Daemon がスレッドごとに `codex app-server` を起動し、標準入出力で JSON-RPC を話します。`codex-cli 0.177.4` のプロトコルで `initialize` / `initialized`、`thread/start` / `thread/resume`、`turn/start` / `turn/interrupt`、`model/list`、`review/start`、`skills/list` を使用します。保存済みのネイティブ ID が見つからない場合や一致しない場合は、別スレッドへ切り替えず再試行不可として失敗します。

モデルと推論は `/models` の候補と `/settings model|reasoning VALUE` で設定します。モデルには Codex の `models[].id` をそのまま指定し、`/models` が返す `reasoning` の値を推論設定に使えます。利用量（`/usage`）は未対応です。

内部 MCP は `default` のスレッドだけに注入します。セッション固有トークンは子プロセスの環境変数と `config.mcp_servers` の `env_vars` で渡し、コマンドライン・永続設定・ログには置きません。シェルツールの環境からはトークンを除去します。MCP 要求ではトークンとスレッドの起点 ID を照合し、欠落・不一致・失効時は拒否します。承認要求は既存の interaction（確認）へ送り、未対応の要求は安全に拒否します。Codex は `default` のみ対応で、`read_only` と `no_tools` は明示的に拒否します。実モデルの有料ターンは自動試験しません。

TUI を使わず JSON-RPC 2.0/NDJSON で接続することもできます。

```sh
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"daemon.hello"}' | "$KASURI_BIN" proxy
```

起動画面に Kasuri のドットロゴを表示します。TUI は Pi のダーク配色を既定で使い、`KASURI_THEME=light` でライト配色、`NO_COLOR=1` で色なしにできます。移植元は [Pi UI のライセンスと出典](tui/pi-ui/README.md) を参照してください。

## ディレクトリ構成

- `cmd/kasuri/` — Go CLI の起動点
- `internal/daemon/` — RPC、セッション管理、内部 MCP
- `internal/harness/` — Pi／ACP／Codex アダプターとプロセス管理
- `internal/store/` — SQLite の初期化、マイグレーション、永続レコードの型
- `tui/` — Node.js の端末 UI

## 実装状況と制約

- SQLite WAL にスレッドと確定履歴を保存します。`run.send` と `run.command` は `thread_id` と `client_msg_id` で冪等です。`run.command` も元の入力（`//review`、`//compact ...`、`$name ...`）を `user_message` として記録し、同じ受付・アクター経路でスレッド状態・休眠復帰・承認処理を扱います。古い Daemon が `run.command` を認識しない場合、TUI は `run.send` にフォールバックせずエラーを表示します。再接続時は `thread.timeline` の `after_seq` で取得できます。生成途中の差分は保存しません。
- プロセスは最初のプロンプトで起動します。アイドル回収とネイティブ Resume、稼働上限到達時の Idle LRU 回収を実装しています。クラッシュ後のプロセス照合・回収は Linux のみです。PID を照合できないプロセスにはシグナルを送りません。
- Pi の内部 MCP は組み込み MCP が有効な版の Pi を使います。ACP は新規作成・再開時の `mcpServers` で `kasuri mcp-bridge` を注入します。OpenCode は Kasuri の非公開トークンと、[OpenCode が付与する起点セッション ID](https://opencode.ai/docs/mcp-servers/#context) の両方を照合します。Codex は `thread/start` / `thread/resume` の `config.mcp_servers` に `kasuri mcp-bridge` を追加し、トークンと起点 ID を `env_vars` で渡します。Codex もトークンと起点 ID の両方を照合し、ID の欠落・不一致とトークン失効時は拒否します。ローカルユーザーと Harness を信頼する構成で、同一 OS ユーザー内のサンドボックスではありません。新規委譲は同じ作業ディレクトリに限定します。異種 Harness への委譲でも親の権限モードを継承します。モデル・推論設定は同じ Harness の場合だけ継承します。別権限コンテキストへのメッセージは送信元を待機させ、TUI の `/review` → `/yes` または `/no` で決定します。待機グラフの閉路は即時拒否します。上限は稼働 8、委譲深度 2、メッセージ連鎖 4 ホップ、宛先ごとの追加メッセージ 4、待機 2 分です。
- 利用量は Pi の稼働セッション内の統計、または OpenCode ホストの当日集計です。プロバイダー側の残量・リセット時刻は取得しません。Pi と OpenCode の権限モードはネイティブ設定を使う `default`、読み取り用の `read_only`、ツールを無効化する `no_tools` です。既存の OpenCode セッションから全拒否を解除する場合は新規スレッドを作成します。OpenCode のモデル指定は `provider/id` 形式です。Codex は `default` のみ対応し、`read_only` と `no_tools` は拒否します。
- **Notion メモの MVP に対する未実装部分:** イベントを公開しない拡張のバックグラウンド作業は検知できません。開始・終了イベントを通知するツールと Pi の `pi-subagents` 非同期イベントはターン終了後も追跡します。
- Linux ローカル経路に加え、一時鍵を使った OpenSSH 接続で切断中の模擬ターン継続と履歴の再同期を確認しています。別ホストのネットワーク経路、WSL 実機、外部モデルの有料ターンは未検証です。Harness 稼働中の RSS と疑似端末の入力→出力時間は検証表に記録しています。Pi と OpenCode の実プロセスでは、ループバックの模擬モデルを使って送信から応答確定までを確認しました。Pi は Daemon 再起動後のネイティブ履歴復元を、OpenCode は別プロセスの MCP 登録が見えないことと `no_tools` の拒否を検証しています。Daemon 単体の一回の計測では、アイドル RSS 11.11 MiB、1,000 スレッドの一覧 7.91 ms、履歴 100 件の再同期 1.28 ms、取得後 RSS 14.72 MiB でした（Harness なし、Linux、ローカルソケット）。

## MCP で調査を委譲する

`list_harnesses` で委譲先を選び、`list_models({"harness":"pi"})` の `models[].id` をプロバイダー名込みで指定します。たとえば `openai-codex/gpt-6-luna` と `openai/gpt-6-luna` は別の指定です。候補の取得は認証や残量を保証しません。

`delegate_task` の引数例（実際の一覧にある ID を使用）:

```json
{
  "harness": "pi",
  "model": "openai-codex/gpt-6-luna",
  "reasoning": "medium",
  "permission_mode": "read_only",
  "prompt": "各ディレクトリの README を読んで概要をまとめて",
  "handoff": {"goal": "構成調査", "summary": "変更は不要"}
}
```

- `permission_mode` を省略すると親と同じ権限です。異種間も委譲時の追加承認はなく、`default` では委譲先の設定次第で編集やシェル実行が可能です。親より強い指定は拒否します（`default` > `read_only` > `no_tools`）。
- `read_only` は Pi で read・grep・find・ls、OpenCode 2 で read・grep・glob を許可します。読み取り先を作業ディレクトリ内に隔離する仕組みではありません。`read_only` と `no_tools` では内部 MCP を注入しないため再委譲はできません。
- TUI で自分のスレッドを読み取り専用にするには F5 または `/settings permission read_only` を使います。子だけを制限したい場合は親を `default` のままにして、委譲時に指定します。

## 検証

要件ごとの証跡と未確認項目は [MVP 検証表](docs/mvp-verification.md) を参照してください。

```sh
go test -race ./...
go vet ./...
KASURI_TEST_OPENCODE=1 go test -run TestOpenCodeV2Smoke -v ./internal/harness
PYTHONDONTWRITEBYTECODE=1 python3 tests/smoke_opencode_loopback.py ./kasuri
PYTHONDONTWRITEBYTECODE=1 python3 tests/smoke_pi_loopback.py ./kasuri
KASURI_TEST_CODEX=1 go test -run TestCodexAppServerSmoke -v ./internal/harness
# Linux: tui/ で npm ci を実行してから
PYTHONDONTWRITEBYTECODE=1 python3 tests/smoke_tui_pty.py ./kasuri
(cd tui && npm ci && npm test)
```

`smoke_opencode_loopback.py` には OpenCode 2 と Pi の両方が必要です。Go の `TestOpenCodeV2Smoke` は一時データ領域で独立した 2 セッション、モデル一覧、解放、再起動後の Resume を検証し、モデルにはプロンプトを送信しません。
