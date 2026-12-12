# CLI / MCP の起動

Linux 用の入口は `cmd/kisage`。リポジトリのルートでビルドする（`go.mod` で `github.com/Kaikei-e/LKAL v0.4.0` を固定）。

```sh
go build -o /tmp/kisage ./cmd/kisage
/tmp/kisage --help
```

## ホスト設定

既定の設定ファイルは `/etc/kisage/host.json`。ホストが注入する `KISAGE_HOST_CONFIG` で変更できる。これは信頼情報であり、エージェントが任意に設定パスや環境変数を変更できる実行境界では使わない。CLI 引数や MCP ツール引数から Actor・Resource・Scope を設定する機能は提供しない。

設定ファイルは root または実行 UID 所有の通常ファイル、権限 `0600`、リンク数1を要求する。経路のシンボリックリンクと、group/other が書き込める直近の親ディレクトリを拒否する。祖先ディレクトリ・設定の注入元・同じ UID からの直接編集を保護する責任は引き続きホストにある。

次の例の絶対パスと `deviceId` を実環境に合わせる。`deviceId` は対象ファイルの `stat -c %d /absolute/path/target.lkal` で確認し、ホストの登録に固定する。inode は原子的置換で変わるため起動ごとの別名検査に使い、継続束縛にはパスとデバイスを使う。

```json
{
  "version": 1,
  "actor": "operator-a",
  "storeId": "shared-store",
  "storeDirectory": "/absolute/private/state",
  "lockDirectory": "/absolute/private/locks",
  "resources": [
    {
      "id": "app",
      "managementRoot": "/absolute/private/managed",
      "targetPath": "/absolute/private/managed/target.lkal",
      "deviceId": 123,
      "declarationFile": "/absolute/declarations/desired.lkal",
      "schemaFile": "/absolute/private/app.schema.lkal",
      "scope": [
        {"path": "/app", "match": "subtree", "permissions": ["Set", "Own", "Delete"]},
        {"path": "/app/port", "match": "exact", "permissions": ["Resolve"]}
      ]
    }
  ]
}
```

`scope` は `exact`（指定パスのみ）、`subtree`（指定パスと子孫）、`root`（全葉。`path` は `/` または空）を指定する。権限は `Set / Delete / Own / Resolve`。空の Scope は全拒否。未知のフィールド・権限・match・設定版、デバイス不一致、重複 Resource・物理別名を拒否する。

`schemaFile` は Resource ごとに指定できる任意の LKAL スキーマファイルである（省略または空文字列ならスキーマ検証は無効、[ADR 0006](ADR/0006-host-bound-lkal-schema-validation.md)）。信頼境界として保護されたホスト設定（`KISAGE_HOST_CONFIG`、既定 `/etc/kisage/host.json`）からのみ受け付け、CLI フラグ・MCP ツール引数・LKAL 宣言文書からの指定や無効化は一切受け付けない。`schemaFile` には以下の規則が適用される。

- クリーンな絶対パス（`filepath.IsAbs(p) && filepath.Clean(p) == p`）であり、ホスト設定ファイル自身・いずれの Resource の `declarationFile`・いずれの Resource の `targetPath` とも（字句上のパスとしても同一物理ファイルとしても）別ファイルであること（違反はコンパイル前に `K103` で拒否）。
- 経路にシンボリックリンクや特殊ファイルを含まない対応ローカル FS 上の通常ファイル（リンク数 `1`）、root または実行 UID 所有、group/other 書込不可（`mode & 0o022 == 0`）、group/other 書込不可の親ディレクトリ、非対応の拡張属性（xattr）なしであること。
- `host.Open` の起動時に1回だけ `schema.Compile` でコンパイルされ、プロセス生存中は不変となる。`schemaFile` を変更した後は、常駐する **`kisage mcp` プロセスを再起動**する必要がある。
- パス不正・保護検査・読込・パース・コンパイルに失敗した場合は診断コード **`K103`** を返し、CLI・`kisage mcp` ともに終了コード **`1`**（入力エラー `64` ではない）で終了する。

1つの Resource（`targetPath`）に対して `declarationFile` は1対1で固定する。これは、(1) MCP エージェント等が未登録の任意ファイル（`/tmp/...` 等）を指定して対象へ適用することを防ぐ第3層の信頼境界（[ADR 0002 §4](ADR/0002-shared-ownership-store-scope-and-trust-boundary.md)、[ADR 0005 §1](ADR/0005-cli-mcp-result-aggregation-and-verification-gates.md)）であり、かつ (2) 同一 `(Actor, Resource)` に対する宣言を単一の完全な意図集合 $D$ として扱い、複数の部分宣言を交互に適用して他方の所有葉を誤って退役（$\sigma_A \setminus D$）させることを防ぐ不変条件（[ADR 0002 §1](ADR/0002-shared-ownership-store-scope-and-trust-boundary.md)）である。

## 初期化と実行

ホストが先にストアとロックのディレクトリを作り、実行 UID 所有の `0700` にする。対象は既存の通常 LKAL ファイルで、宣言とは別ファイルにする。管理ルート以下は group/other 書込不可とし、Provider の Linux/FS・メタデータ条件を満たす必要がある。

ホスト管理者が一度だけ実行する初期化は次のとおり。既存のストアを上書きせず、通常実行と同じ共有ストアロックを使う。通常実行ではストアの欠落・破損・停止マーカーを空ストアとして扱わない。

```sh
export KISAGE_HOST_CONFIG=/absolute/private/host.json
/tmp/kisage init-store
/tmp/kisage plan /absolute/declarations/desired.lkal -detailed-exitcode -json
/tmp/kisage apply /absolute/declarations/desired.lkal -json
/tmp/kisage prune /absolute/declarations/desired.lkal -json
/tmp/kisage explain /absolute/declarations/desired.lkal /app/port -json
/tmp/kisage adopt /absolute/declarations/desired.lkal /app/port --expect TOKEN --owner-revision REV -json
/tmp/kisage release /absolute/declarations/desired.lkal /app/port --expect TOKEN --owner-revision REV -json
```

`TOKEN` と `REV` は `explain` の現在の出力（JSON では `.explanation.conditionToken` と `.explanation.ownerRevision`）を使う。`init-store` は初期化専用の管理操作で、隔離・PendingConflict・停止状態を解除する復旧機能ではない。また、収束後の対象 `.lkal` ファイルから `.env` 等の外部形式へ値を投影する場合は、自前で LKAL 構文をパースする代わりに `lkal json -plain /absolute/private/managed/target.lkal`（または `lkal get -r`）を用いることで、ブロック構文とラベル圧縮構文の差異を意識せず正規化された JSON として読み取れる。

MCP ホストは同じ保護された環境で `/tmp/kisage mcp` を起動する。stdin/stdout は改行区切り JSON-RPC 専用、起動エラーは stderr に出す。対応する MCP プロトコル版はリクエストごとの `_meta` による `2026-07-28` と `initialize` による `2025-11-25` であり、`server/discover` を実装する。`_meta`（`clientInfo` を含む）は受け付けるが、Actor・Resource・Scope・スキーマの決定には一切使用しない。公開ツールは ADR 0005 の6件だけで、初期化機能やスキーマ引数・ツールは追加しない。

## スキーマ検証・弁別子切替・診断コード（ADR 0006）

Resource に `schemaFile` を束縛した場合、次の2段階で検証を行う（[ADR 0006](ADR/0006-host-bound-lkal-schema-validation.md)）。

1. **`plan` の純粋早期検証**: 環境変更（`Changes`）が1件以上あり、観測スナップショットに `Opaque` と `Unknown` が含まれない場合、予測変更後レコードに対して `(*Schema).ValidateValue` を実行する（`Opaque`/`Unknown` を含む場合や環境変更ゼロ時は `Match_A(d)` 不動点保持のためスキップ）。違反時は **`K104`** を発行してバッチ全体を `Blocked`（全件抑止）とする。
2. **Provider の rename 前権威検証**: `ApplyBatch` 時にパッチ・Frame Condition 検証・フォーマット後の出力を再パースし、`os.Root.Rename` の直前に `(*Schema).Validate` を実行する。違反時は **`K104`** 付きの **`NotApplied`**（`ReceiptNotApplied`）を返し、対象ファイルを一切書き換えない。事前条件拒否であるため、契約違反（`K501`）や Resource 隔離（`K503`）には絶対にしない。

### 弁別子切替フロー（`apply` → `prune`）と空 Record 制約

- **2段階の切替手順**: LKAL 0.3 の `discriminator` / `variant` を持つレコードで弁別子を切り替える際、`apply` は値を削除しないため、`ModeApply` では `(*Schema).InactiveVariantFields` が返したパスのうち**自 Actor 所有の退役 `Created` 葉（`K604` / `PruneRequired`）のみ**をメモリ上の仮想 prune 済み（as-if-pruned）クローンから除いて検証する（実ファイルには旧葉を残し、LKAL の20件エラー上限による他違反の隠蔽も防ぐ）。
- クローン検証が通れば `apply` は新バリアントを反映して完了し（`summary.convergence` は `NotConverged`）、助言 **`K605`**（`nextAction: "prune"`）と `inactiveVariantFields`（通常実行ではバッチが実際に `Applied` になった場合にのみ出力）を出力する。続いて **`kisage prune`** を実行して旧バリアント葉を削除すると `Converged` になる。なお切替前の `kisage plan` では、`plans.apply` が `Planned`（`K605` あり）になる一方、`plans.prune` は切替前状態での削除となるため `K104` でブロック表示になる。
- **非許容ケースと空 `Record` の制約**: 非活性パスが `Record` 型である場合や、未所有・他 Actor 所有・退役 `Modified`・ドリフト済み葉である場合は `ModeApply` でも許容せず **`K104`** でブロックする。また `prune` は最後の葉を削除した後に空になった親 `Record` を自動削除しない（[ADR 0001 §4](ADR/0001-leaf-path-projection-and-observation-sum-type.md)）。空 `Record` の残留により必須欠落や空の非活性バリアント `Record` 等のスキーマ違反が生じる場合、`prune` は **`K104`** でブロックし、`nextAction` に管理者による手動整理等の手順を提示する。

### 診断コード一覧と LKAL エラー展開

- **診断コード（`K101`–`K605`）**: 従来のコードに加え、ADR 0006 で以下を追加した。
  - `K103`（`CodeSchemaCompileError`）: `schemaFile` のパス不正・保護検査・読込・パース・コンパイル失敗（終了コード `1`）。
  - `K104`（`CodeSchemaViolation`）: スキーマ検証違反（全件抑止 `Blocked` / Provider `NotApplied`、終了コード `1`）。
  - `K605`（`CodeSchemaInactiveVariantPendingPrune`）: `ModeApply` で許容された非活性バリアント葉の残留助言（非 `Blocker`、`nextAction: "prune"`）。
  - その他の既存コード: `K101`（入力・宣言構文不正）、`K102`（非ルート空 `Record`）、`K201`–`K206`（所有・構造・ドリフト・移行・Pending・未所有値衝突）、`K301`–`K302`（観測不能・`Opaque`）、`K401`（`Scope` 拒否）、`K501`–`K503`（契約違反・不定・隔離）、`K601`–`K604`（回復由来・権利放棄・解放待ち・`prune` 要求）。
- **1エラー1診断の展開**: 宣言パース（`K101`）、対象観測・パッチ前パース（`K301`）、スキーマ読込／コンパイル（`K103`）、スキーマ検証（`K104`）では、`*lkal.ErrorList` の各 `*lkal.Error` ごとに1件の診断へ展開する。`reason` は LKAL がファイル名と位置を返す場合に **`[<Lxxx> at <file>:<line>:<col>] <msg>`**、位置のみ分かっている場合に **`[<Lxxx> at <line>:<col>] <msg>`**、位置を持たない場合（`plan` の早期検証など）は **`[<Lxxx>] <msg>`** 形式となり、`path` と `nextAction`（`lkal.Error.Hint` 由来）が付与される。

## 結果と検証範囲

`-json` は `schemaVersion: "1"` を維持し、宣言不備や実行開始前の失敗にも結果スキーマを返す。宣言を読めた場合は、パース失敗でもそのバイト列の digest を保持する。読込前の失敗は `declarationDigest: ""`、Resource を選べなかった失敗は `resource: ""` とし、値を捏造せず理由を診断に残す。失敗時の収束は `Unknown`。通常の入力エラー（`K101` / `K102`・CLI 用法エラー）は64、`K103` / `K104` および `plan -detailed-exitcode` の失敗は1。MCP も同じ文書を `structuredContent` と JSON テキストの双方に返す。

スキーマ機能に伴う JSON 出力の追加フィールドはすべて `omitempty` の加法的拡張であり、該当値がない場合は省略される。

- `PlanDocument` / `CommandDocument` 直下: `schema`（`{ "id": "...", "version": "..." }`）。
- `normalExecution`（`CommandDocument` の `normalExecution`、および `PlanDocument` の `plans.apply.normalExecution` / `plans.prune.normalExecution`）: `inactiveVariantFields`（`[]string`、許容された非活性バリアント葉の正準 `/` パス一覧）。通常実行（`CommandDocument` の `normalExecution`）では、バッチが実際に `Applied` になった場合にのみ出力され、`NotApplied` やブロック時は省略される。
- `explanation`（`explain` のみ）: `inactiveVariant`（`bool`）、`schemaDefault`（`string`、`(*Schema).Complete` による読み取り専用値で、対象ファイルや所有ストアには書き込まない）。

通常のテキスト表示もパス別状態・操作・観測値・目標値・権限・回復候補・診断・次操作を表示する。`plan` の回復は仮想であり、Stabilize と保存を成功済みと扱わない。

Go の履歴検査は、初期 `Created` に独立したテスト履歴を要求し、新規作成の観測・Applied 契約検証・Stabilize・Commit の証跡から履歴を引き継ぐ。ストアの `Created` という値だけを履歴の根拠にしない。これらは実行可能な適合性検査であり、Lean の証明ではない。[検証状況](verification-status.md) と ADR 0005 の未完了ゲートは引き続き適用される。
