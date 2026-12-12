# kisage

**[English (README.md)](README.md)** | **日本語**

**kisage**（きさげ）は、[LKAL](https://github.com/Kaikei-e/LKAL)（`go.mod` で `v0.4.0` を固定）文書を目標状態の基準（定盤）として読み、明示的な変更権限（`Scope`）・共有所有ストア（$\sigma$）・検証可能な Provider 契約の下で、許可された葉パスの差分のみを条件付きで適用する決定論的な Reconciler です。

> **ステータス: Phase 0〜3 形式検証・参照実装**
> Go による純粋計画（`plan/`）・共有所有と原子ファイルストア（`ownership/`）・ロック付き実行プロトコルと回復（`protocol/`）・Linux LKAL ファイル Provider（`provider/`）・ホスト設定束縛付き CLI / MCP stdio サーバー（`host/`, `cli/`, `mcp/`, `cmd/kisage`）の参照実装に加え、Lean 4 による形式証明（`Kisage/*.lean`：純粋 `Plan` 安全性11定理〔`1a`〜`1c`・`10b` を含む〕・プロトコル9帰納的不変条件と遷移安全性定理・有限実行収束と ESR 候補ランク関数を `sorry`/`sorryAx` ゼロで機械検証）および 1,728 ケースの操作・所有記録ペイロードまで比較する Lean/Go 差動試験（`kisage-drt`）を備えています。ADR は `proposed` であり、実機電源断耐久性はプロセス試験の対象外です。[検証状況](docs/verification-status.md) を参照してください。

## 主な特徴

- **Policy と Mechanism の分離**: LKAL に変数展開やテンプレート等の計算言語を足さず、構文木と等価比較（`Equal`）のみを扱います。「許可された範囲内で事前条件を検査して収束させる機構」に特化し、既定ではスキーマ非依存ですが、必要時はホスト設定 `host.json` の任意 `schemaFile` でオプトインの LKAL スキーマ検証を束縛でき（[ADR 0006](docs/ADR/0006-host-bound-lkal-schema-validation.md)）、`examples/healthcheck` ではコンシューマ側検証の例を示しています。
- **変更範囲の厳格な限定と構造保存**: 宣言葉パス集合と自 Actor の所有履歴 $M_A(d, \sigma) = D \cup \mathrm{dom}(\sigma_A)$ のみを照合し、宣言外の兄弟設定・コメント・`Opaque` ノードを保存します。未作成の中間 `Record` はブロックとして具現化し、空になった祖先 `Record` の自動削除は行いません。
- **保守的な削除（`apply` と `prune` の分離）**: 作成・更新（`apply`）と退役削除（`prune`）を分離します。自動削除が許されるのは、自 Actor による `Absent → Present` の作成が確認された `Origin = Created` の葉のみです。LKAL の `discriminator` / `variant` 切替時は、`apply` が自所有の退役 `Created` 非活性バリアント葉（`K605`・`inactiveVariantFields`）をメモリ上の仮想 prune 済み検査で一時許容し、後続の `prune` で安全に削除します。
- **競合・ドリフト時の推測解決禁止**: 所有権衝突、構造不一致（`Leaf` と `Record`/`Opaque`）、スキーマ違反、外部変更ドリフトを推測で上書きせず、構造化診断コード（`K101`〜`K605`、LKAL のパース／スキーマ検証エラーは `*lkal.Error` ごとに `[<Lxxx> at <file>:<line>:<col>]`・`[<Lxxx> at <line>:<col>]`・`[<Lxxx>]` 接頭辞付きで展開）と付与 `Scope` に応じた `nextAction` を返して当該モードの通常変更を全件抑止します。
- **実環境を変えない明示的解消（`adopt` / `release`）**: ドリフト追認や所有権放棄は、独立した `Own + Resolve` 権限・観測条件トークン（`--expect`、`.explanation.conditionToken`）・所有版（`--owner-revision`、`.explanation.ownerRevision`）を要求する明示コマンドで行い、対象ファイル自体は書き換えません。
- **ホスト設定に束縛された信頼境界**: Actor 識別子、1対1の `declarationFile ↔ targetPath` 束縛、`deviceId`、任意の `schemaFile`（保護読込規則・起動時1回コンパイル・変更時は `kisage mcp` 再起動要）、および `Scope` 権限は保護されたホスト設定（`0600`、`KISAGE_HOST_CONFIG`／既定 `/etc/kisage/host.json`）からのみ読み込み、CLI の `--actor` や MCP 引数の `actor`、宣言／CLI／MCP からのスキーマ指定は無視します。

## CLI / MCP インターフェース

| コマンド | MCP ツール | 概要 |
| :--- | :--- | :--- |
| `kisage plan FILE [-json] [-detailed-exitcode]` | `kisage_plan` | 読み取り専用プレビュー（仮想回復案・`Apply`/`Prune` 計画・診断の表示） |
| `kisage apply FILE [-json]` | `kisage_apply` | 条件付き `Set`、一致採用、退役 `Modified` の管理解除を実行（環境削除はしない） |
| `kisage prune FILE [-json]` | `kisage_prune` | 退役した `Origin = Created` 葉の条件付き削除を実行（作成・更新はしない） |
| `kisage explain FILE PATH [-json]` | `kisage_explain` | 観測・所有・権限・停止理由・`--expect` トークン（`.explanation.conditionToken`）・`--owner-revision`（`.explanation.ownerRevision`）を表示 |
| `kisage adopt FILE PATH --expect TOKEN --owner-revision REV [-json]` | `kisage_adopt` | 既存の表現可能な葉を `Origin = Modified` として明示採用（`Own + Resolve` 必須、ファイル不変） |
| `kisage release FILE PATH --expect TOKEN --owner-revision REV [-json]` | `kisage_release` | 自所有の記録と `Created` 削除権を明示放棄（`Own + Resolve` 必須、ファイル不変） |

`go build -o /tmp/kisage ./cmd/kisage` でビルドできます。同一バイナリで `kisage init-store`（一度限りの共有ストア管理初期化、MCP 非公開）、`kisage mcp`（改行区切り JSON-RPC 2.0 stdio サーバー）、および `--version` / `--help` を提供します。終了コードは通常時が `0`（完了）・`1`（エラー／停止）・`64`（入力・用法エラー）、`plan -detailed-exitcode` が `0`（差分なし）・`1`（エラー／停止）・`2`（実行候補または `Deferred` 差分あり）です。保護されたホスト設定・ストア初期化・MCP 起動手順は [CLI / MCP の起動](docs/cli.md) を参照してください。

## 検証・ドキュメント

```sh
lake build
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
docdag validate && docdag lint --strict
```

実用的な作例として、[kisageで設定するURL死活監視CLI](examples/healthcheck/README.md#japanese)があります。ローカルAPIですぐに試せ、監視先の更新・手元の設定の保存・明示的な削除・ドリフト検出を体験できます。

仕様群は [DocDag](https://github.com/Kaikei-e/DocDag) により依存関係と文書構造が検証されています。

- **[`docs/PRINCIPLE.md`](docs/PRINCIPLE.md)** — 設計憲章（7原則・3層安全保証境界・信頼の根・明示的限界）
- **[`docs/ADR/`](docs/ADR/README.md)** — アーキテクチャ決定記録（[ADR 0001](docs/ADR/0001-leaf-path-projection-and-observation-sum-type.md)〜[0006](docs/ADR/0006-host-bound-lkal-schema-validation.md)）
- **[`docs/samples/required-counterexamples.md`](docs/samples/required-counterexamples.md)** — 必須反例サンプル #1〜#60
- **[`docs/verification-status.md`](docs/verification-status.md)** — 形式検証・実装状況マトリクス

## ライセンス

Apache License 2.0（詳細は [LICENSE](LICENSE) を参照）。
