---
title: "ホスト束縛のオプトイン LKAL スキーマ検証・構造化診断・バリアント切替時の Apply/Prune 協調"
status: proposed
date: 2026-12-13
depends-on: ["0001", "0002", "0003", "0004", "0005"]
affected_packages: ["model", "observation", "projection", "plan", "provider", "protocol", "host", "cli", "mcp", "examples"]
---

# 0006: ホスト束縛のオプトイン LKAL スキーマ検証・構造化診断・バリアント切替時の Apply/Prune 協調

## コンテキスト

kisage は初期構築時（2026-10-29 時点）から `go.mod` で v0.2.0 以前の未タグ LKAL コミット `v0.0.0-20261028150344-a3f99a87c27d`（コミット `a3f99a87c27d`）を参照し、2026-12-11 に Dependabot によって `v0.2.0` へ更新された。今回、`go.mod` の LKAL 依存先をタグ付きリリース **`github.com/Kaikei-e/LKAL v0.4.0`**（2026-12-09 リリース）へ固定する。併せて Go を `go 1.27.4` から `go 1.27.5` へ上げる。これは LKAL 対応とは独立した標準ライブラリの脆弱性修正（`govulncheck` が到達可能と報告する `GO-2026-7038`・`GO-2026-7049`・`GO-2026-7051`・`GO-2026-7052`）であり、本 ADR の決定内容には影響しない。これは [[0005]] §4 の Phase 0 実装前決定事項「依存実装: LKAL コミット・Go バージョンの固定と必要仕様の実装確認」を前進させるものである（本 ADR は [[0005]] 本体を改変せず、固定対象リリースと利用契約を独立して記録する）。

LKAL `v0.4.0`（[`github.com/Kaikei-e/LKAL@v0.4.0`](https://github.com/Kaikei-e/LKAL/tree/v0.4.0)）は、ルートパッケージの `Parse` / `Format` / `Equal` / `ToJSON` / `FromJSON` の出力と意味論を一切変更せず（`CHANGELOG.md`、`parser.go`、`format.go`、`value.go`、`json.go`）、以下の公開機能を追加している。

- `github.com/Kaikei-e/LKAL/schema` サブパッケージ: スキーマ言語 `"0.2"`（`schema/meta.lkal`）および `"0.3"`（`schema/meta-0.3.lkal`、`discriminator` / `variant`・`unit-scales`・排他境界・フィールド群制約・`key-ref` 等）、コンパイル API `Compile` / `CompileFile` / `(*Schema).ID` / `(*Schema).Version`（`schema/schema.go`）、検証 API `(*Schema).Validate` / `(*Schema).ValidateValue`（`schema/validate.go`、検証コード `L501`〜`L512`、コンパイルコード `L601`〜`L607`、上限 `maxErrors = 20` は `schema/errors.go`）、宣言的デフォルト API `(*Schema).Default` / `(*Schema).Complete`（`schema/complete.go`）、および非選択バリアント専用フィールドの読み取り専用クエリ `(*Schema).InactiveVariantFields`（`schema/inactive.go`、LKAL ADR 0016）。
- ルートパッケージ `github.com/Kaikei-e/LKAL`: 論理パス `lkal.Error.Path`（`errors.go`）、構文木上のソース位置逆引き `(*lkal.File).Locate`（`locate.go`）、および値の構造妥当性検査 `lkal.ValueHint`（`path.go`）。

一方で、`docs/PRINCIPLE.md`（§1.2「Policy と Mechanism の分離」、§4.3「葉パス間の意味的共起制約の非検証」、§5「非目標」）は業務ドメイン固有の妥当性検査を kisage 本体の責務から切り離している。kisage コア自体はポリシー非依存（policy-free）にとどまり、**スキーマはホスト運用者が与えるポリシー、LKAL `schema` パッケージはその検査機構（mechanism）**として分離する必要がある。したがって、kisage におけるスキーマ検証は既定無効の**オプトイン**かつ**ホスト設定束縛**でなければならない。

この導入にあたり、次の4つの設計課題を整合的に解決する必要がある。

1. **信頼境界と起動時コンパイル失敗の扱い**:
   スキーマを宣言ファイル・CLI フラグ・MCP 引数から指定させると、信頼されない呼び出し側がスキーマを差し替えたり無効化したりでき、[[0002]] §4 の第3層信頼境界が破られる。また、ホスト設定側のスキーマ読込・コンパイル失敗は通常の宣言用法エラー（終了コード `64`）と区別して報告する必要がある。
2. **純粋計画（`plan`）と権威的実行（`Provider.ApplyBatch`）の2点検証と非隔離性**:
   `plan` 段階で早期にスキーマ違反を通知しつつ、実環境へのファイル置換直前にも完全なフォーマット済みファイルに対して権威的な検証を行いたい。同時に、`plan` パッケージは I/O を持たない純粋関数（`scripts/agent-harness/guard_kisage_invariants.py` の純粋層境界）であり、`Opaque` / `Unknown` を含む観測スナップショットから完全な LKAL 文書を再構成できない場合がある。さらに、スキーマ違反は適用前条件の不成立であって Provider 契約違反（`K501`）や Resource 隔離（`K503`、[[0004]] §2）にしてはならず、環境変更を伴わない収束済み状態の不動点性（[[0005]] §3.1 定理6）も損なってはならない。
3. **LKAL 0.3 `discriminator` / `variant` 切替と `Apply` / `Prune` 分離の衝突**:
   [[0003]] §1 は作成・更新（`apply`）と退役 `Created` 葉の削除（`prune`）を厳格に分離している。しかし LKAL 0.3 の `discriminator` / `variant` 制約を持つレコードで弁別子を旧バリアントから新バリアントへ切り替えると、`apply` は旧バリアントの退役 `Created` 葉を削除できないため変更後ファイルに旧葉が残留して `L503` 違反となり、逆に `prune` を先行させると旧バリアントの必須フィールドを壊してやはり違反となる。さらに `Validate` / `ValidateValue` は 20 件でエラー一覧を打ち切る（`schema/errors.go`）ため、許容対象の `L503` を結果から単純に間引くだけでは別の違反が隠蔽される。
4. **構造化診断・後方互換な JSON / MCP 契約・形式検証との整合**:
   `projection/projection.go` や `provider/lkal_file_provider.go` は従来 `*lkal.ErrorList` を単一の文字列に畳み込んでいたため、複数エラーや `Error.Path`・`Hint` が失われていた。これらを機械判読可能な診断配列へ展開しつつ、[[0005]] の `schemaVersion: "1"` JSON 契約、6ツールの MCP インターフェース、および Lean 4 モデルと 60 反例ゲートを壊さずに統合する必要がある。

## 決定

タグ固定の `github.com/Kaikei-e/LKAL v0.4.0` を前提に、保護された `host.json` の任意フィールド `schemaFile` でオプトインのスキーマ検証をホスト束縛し（読込・コンパイル失敗は `K103`・終了コード `1`）、Provider の rename 前権威検証（違反時は `NotApplied`・環境変更ゼロ・`K501`/`K503` 禁止）と `plan` の純粋早期検証（`Opaque`/`Unknown` 時はスキップ、違反時は `K104` で全件抑止、環境変更ゼロ時は不動点保持のため非実行）の2段階で検査するとともに、`ModeApply` における弁別子切替では `(*Schema).InactiveVariantFields` と自所有 `K604` の積集合葉のみを除去した as-if-pruned クローン上で再検証して助言 `K605`（次操作 `prune`）を発行し、`(*Schema).Complete` は `explain` の読み取り専用 `schemaDefault` のみに限定し、全経路の `*lkal.ErrorList` を1エラー1診断へ構造化展開した上で、JSON `schemaVersion: "1"`（加法的 `omitempty` 拡張のみ）・MCP 6ツール不変・`lkal.ValueHint` 差分テスト・`examples/healthcheck` コンシューマ検証・Lean 4 および 60 反例ゲート不変を定める。

### 1. `host.json` への `schemaFile` 束縛と起動時コンパイル（`K103`）

- `host/config.go` の `ResourceConfig` にオプトインの任意フィールド `schemaFile`（JSON キー `"schemaFile"`）を追加する。省略または空文字列の場合は当該 Resource にスキーマを束縛しない（既存と同一動作）。
- **信頼境界（[[0002]] §4）**: スキーマファイルの指定は保護されたホスト設定（`KISAGE_HOST_CONFIG`、既定 `/etc/kisage/host.json`）からのみ受け付ける。CLI フラグ（`cli/args.go`）、MCP ツール引数（`mcp/tools.go`、`mcp/server.go`）、および LKAL 宣言文書自身からスキーマパスや検証無効化を指定する手段は一切提供しない。
- **保護ファイル読込規則**: `schemaFile` が指定された場合、`host/config.go`（`LoadConfig`）および `provider/file_policy.go`（`InspectLocalFile` / `ValidateLocalFilesystemMagic`）の他保護ファイルと同一の検証を適用する。
  - クリーンな絶対パス（`filepath.IsAbs(p) && filepath.Clean(p) == p`）であり、ホスト設定ファイル自身・いずれの Resource の `declarationFile`・いずれの Resource の `targetPath` とも（字句上のパスとしても同一物理ファイルとしても）重複・同一ファイルでないこと。違反はスキーマコンパイル前に `K103` として拒否する。
  - 経路全成分にシンボリックリンク・特殊ファイル（FIFO・デバイス・ソケット等）を含まず、対応ローカルファイルシステム上の通常ファイルかつリンク数 1（`LinkCount == 1`）であること。
  - 実行 UID または root 所有、owner-only パーミッション（`mode & 0o077 == 0`）、直近親ディレクトリが group/other 書込不可（`!ParentWritableOther`）、かつ非対応の ACL・拡張属性を持たないこと。
- **起動時1回コンパイルと不変性**: `host.Open`（`host/config.go` の `prepare`）時に1回だけ `schemaFile` を読み込み、`schema.Compile(schemaPath, raw)`（`github.com/Kaikei-e/LKAL@v0.4.0` の [`schema/schema.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/schema.go)）で不変の `*schema.Schema` を構築して当該 Resource へ束縛する。コンパイル済み `*schema.Schema` はプロセス生存中不変とし、実行ごとの再読込・ホットリロードは行わない。
- **失敗時の診断と終了コード**: `schemaFile` のパス不正・禁止ファイル（ホスト設定ファイル自身・各 Resource の `declarationFile` / `targetPath`）との重複または同一物理ファイル違反・保護検査失敗・読込失敗・LKAL パース失敗・`schema.Compile` 失敗（`L601`〜`L607` 等）は、新規診断コード **`K103`**（スキーマ設定／コンパイルエラー）として報告し、CLI・`kisage mcp` ともに**終了コード `1`**（`cli.ExitCodeError`）で終了する（`cli/exitcode.go` の `IsUsageError` 対象 `K101`/`K102` による終了コード `64` には含めない）。

### 2. 2段階のスキーマ検証ポイント（Provider 権威検証・`plan` 純粋早期検証・`K104`）

スキーマが束縛された Resource では、以下の2箇所でスキーマ検証を行う。

| 検証ポイント | 層・対象 | 実行条件 | 違反時の挙動 |
| :--- | :--- | :--- | :--- |
| **1. 権威的検証（rename 前）** | `provider/lkal_batch.go`・`provider/lkal_file_provider.go`。バッチ適用・Frame Condition 検証・`f.Format()` 後のパッチ済み LKAL ファイルを再パースした `*lkal.File` に対し `(*Schema).Validate` を実行 | `ApplyBatch` 呼び出し時（`EnvironmentOps` 非空）、`os.Root.Rename` の直前 | `K104` 診断付きの **`ReceiptNotApplied`** を返し、対象ファイルの変更はゼロ。`protocol/stages.go` が `Pending` を `PreviousEntry` へ巻き戻し、`MetadataCandidates` も保存しない（`summary.execution = Blocked`、終了コード `1`）。**`K501`（契約違反）や `K503`（Resource 隔離）には決してしない**（[[0004]] §2） |
| **2. 純粋早期検証（計画内）** | `plan/pipeline.go`・`plan/gate.go`。`observation.Snapshot`（`observation/snapshot.go`）から再構成した現在レコードへ `Changes` を適用した予測変更後 `lkal.Record` に対し `(*Schema).ValidateValue` を実行 | `Gate` 通過後に `Changes`（環境変更 `EnvironmentOps`）が1件以上あり、かつスナップショットに `Opaque` と `Unknown` が含まれない場合 | **`K104`** を発行し、[[0003]] §1 の全件可否ゲートにより**バッチ全体を `Blocked`** とし、`Changes`・`MetadataCandidates`・`OwnershipUpdates` を全件抑止（`Suppressed`）。`plan -detailed-exitcode` は終了コード `1` |

- **観測不完全時のスキップ**: `observation.Snapshot` に `Present(Opaque)` または `Unknown` が含まれる場合、完全な LKAL `Record` を損失なく再構成できないため、`plan` 側の早期検証はスキップする。この経路でも、実行時には Provider の権威的 rename 前検証（実ファイル全体からパースしたパッチ済み `*lkal.File` に対する `Validate`）が必ず実行される。
- **不動点性の保存（環境変更ゼロ時は非検査）**: 計画が環境を変更する `Changes`（`EnvironmentOps`）を1件も生成しない場合（完全収束 `NoOp`、および実ファイルを書き換えない `MetadataCandidates` のみの経路、`adopt` / `release`）はスキーマ検証を実行しない。これにより、既存の収束済み状態における `Match_A(d)` の不動点性（[[0005]] §3.1 定理6）と、非変更操作の独立性を保持する。
- **非隔離の厳守**: スキーマ検証は `os.Root.Rename` 前の事前条件検査であり、適用後に不変条件を破る Provider バグではない。したがって、Provider 側のスキーマ違反は常に `ReceiptNotApplied` + `K104` とし、[[0004]] §2 手順5〜6の契約違反（`K501`）・Resource 隔離（`K503`）経路へ流してはならない。

### 3. 弁別子切替と `Apply` / `Prune` 分離の協調（`InactiveVariantFields`・as-if-pruned クローン・`K605`）

LKAL 0.3 の `discriminator` / `variant` を持つレコードで弁別子を切り替えるとき、`apply` は退役 `Created` 葉を削除できず（[[0003]] §1）、`prune` は弁別子切替前に先行実行できない。この2段階遷移（`apply → prune`）を安全に成立させるため、次の規則を定める。

1. **`ModeApply` における許容葉の厳密な条件**:
   `ModeApply` のスキーマ検証（`plan` の早期検証および Provider の権威的 rename 前検証の双方）において、変更後レコードに対する `(*Schema).InactiveVariantFields(postRecord)`（`github.com/Kaikei-e/LKAL@v0.4.0` の [`schema/inactive.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/inactive.go)、LKAL ADR 0016）の返却パス集合のうち、**次の2条件を同時に満たす葉パスのみ**を残留許容対象とする。
   - 当該パスが `InactiveVariantFields` に含まれること。
   - 当該パスが**葉**（`lkal.Record` ではない）であり、かつ当該計画の `ModeApply` 分類において自 Actor 所有の退役 `Created` 葉・`PruneRequired`（`K604`、`StateRetiredCreatedPrunable`、`plan/select_mode.go`）と判定されていること。
2. **as-if-pruned クローン上での検証**:
   - 検証には、変更後データ（`plan` では予測後 `lkal.Record`、Provider ではフォーマット済みパッチ後 `*lkal.File` の複製）から上記の許容葉パスだけをメモリ上で除去した **「prune 済みとみなしたクローン（as-if-pruned clone）」** を作り、そのクローンに対して `ValidateValue` または `Validate` を実行する。
   - これにより、LKAL の `maxErrors = 20` 上限（`github.com/Kaikei-e/LKAL@v0.4.0` の [`schema/errors.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/errors.go)）が許容済み `L503` で消費されて別の真のスキーマ違反（型不一致 `L501`・必須欠落 `L502`・範囲外 `L504` 等）が隠蔽されることを防ぐ（`InactiveVariantFields` 自体に20件上限はない。LKAL ADR 0016 §1）。
   - **重要**: 実ファイルへ書き込む対象は元のパッチ済みファイルであり、as-if-pruned クローンではない。`apply` が環境から葉を削除しないという [[0003]] の不変条件は厳密に維持される。
3. **助言診断 `K605` の発行**:
   - 許容葉が存在し、as-if-pruned クローン上の検証が通った場合、許容された各パスについて新規診断コード **`K605`**（非活性バリアント葉の残留・`prune` 待ち）を助言（非 `Blocker`）として発行し、`nextAction` に `prune`（`plan.NextActionPrune`）を設定する。退役 `Created` 葉が残っているため、`summary.convergence` は引き続き `NotConverged`（[[0003]] §2）となり、次ステップの `kisage prune` によって実環境から除去されて完全収束する。
4. **許容対象外の厳格なブロック（`K104`）**:
   - `InactiveVariantFields` に含まれていても、**`Record` 型の非活性フィールドキー**（`prune` は葉しか削除できず空 `Record` が残るため `apply → prune` だけでは解消不能）、**未所有葉・他 Actor 所有葉・退役 `Modified` 葉・ドリフト済み退役 `Created` 葉**（`K604` に該当しない葉）、および**その他のあらゆるスキーマ違反**（未知フィールド、`reserved`、必須欠落、型・範囲・群制約・`key-ref` 違反等）は一切許容せず、**`K104` でバッチ全体をブロック**する。
5. **`ModePrune` における空 `Record` 残留の扱い**:
   - [[0001]] §4 の規則どおり、`prune` は最後の葉を削除した後に残る空 `Record` を自動清掃しない。その結果、`ModePrune` の削除バッチによって空になった `Record`（またはその配下）がスキーマ違反（必須フィールド欠落 `L502`、非活性バリアントの空 `Record` 残留 `L503`、`at-least-one` 違反等）を引き起こす場合、`prune` は空 `Record` を自動削除せず **`K104` でブロック**し、空になった `Record` への信頼された管理手順（手動整理またはスキーマ設計の調整）を `nextAction` ガイダンスとして提示する。

### 4. `(*Schema).Complete` の読み取り専用限定利用（`explain` の `schemaDefault`）

- LKAL の `(*Schema).Complete`（`github.com/Kaikei-e/LKAL@v0.4.0` の [`schema/complete.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/complete.go)）は、**`kisage explain` / `kisage_explain`（`plan/explain.go`、`cli/aggregate.go`）の読み取り専用出力 `schemaDefault` の算出にのみ使用する**。
- `Complete` が補完するスキーマ既定値は、対象ファイルへ書き込まず、`apply` の `Set` 候補にも注入せず、所有ストア $\sigma$ にも登録しない。これにより、未宣言パスの非変更（Frame Condition、[[0001]] §4・[[0002]] §4）と、`Origin = Created` が自 Actor の明示宣言に基づく `Absent → Present` 作成のみを表す不変条件（[[0002]] §2）を守る。

### 5. `*lkal.ErrorList` の構造化診断展開・JSON `schemaVersion: "1"` 互換・MCP 非拡張

- **全経路での `*lkal.ErrorList` 展開**:
  宣言パース（`projection/projection.go`）、対象ファイル観測・パッチ前パース（`provider/lkal_file_provider.go`、`provider/lkal_batch.go`）、スキーマ読込・コンパイル（`host/config.go`）、およびスキーマ検証（`plan`、`provider`）のすべての経路で、LKAL が返す `*lkal.ErrorList`（`github.com/Kaikei-e/LKAL@v0.4.0` の [`errors.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/errors.go)）を1件ずつ `model.Diagnostic` へ展開する（1つの `*lkal.Error` につき1つの `model.Diagnostic`）。
  - `Code`: 宣言パースは `K101`、スキーマ読込・コンパイルは `K103`、スキーマ検証違反は `K104`、対象ファイルパース不能は `K301`。
  - `Path`: `lkal.Error.Path`（正準 `/` パス）を `model.ParsePath` で `model.Path` に変換して設定する（空の場合は空 `Path`）。
  - `Reason`: LKAL のエラーコードと位置を先頭に付与した形式とし、LKAL がファイル名と位置を返す場合は **`"[<Lxxx> at <file>:<line>:<col>] <msg>"`**、位置のみ分かっている場合は **`"[<Lxxx> at <line>:<col>] <msg>"`**、位置を持たない場合（`plan` の早期検証の `ValidateValue` 等）は **`"[<Lxxx>] <msg>"`** 形式とする。
  - `NextAction`: `lkal.Error.Hint` を設定する（`ModePrune` の空 `Record` ガイダンス等、kisage 側の手順案内が必要な場合はこれを補う）。
  - 出力順序は引き続き `model.SortDiagnostics`（`model/errors.go`、パス順 → コード順 → 理由順）で決定論的に整列する。
- **新規診断コード（`model/errors.go`）**:
  [[0005]] §2 の最低集合（`K102`〜`K604`、参照実装の `K101` を含む）に以下を追加する。
  - `K103`: スキーマファイルの読込・保護検査・コンパイル失敗（ホスト起動／実行失敗、終了コード `1`）。
  - `K104`: スキーマ検証違反（全件抑止 `Blocker`、`summary.execution = Blocked`、終了コード `1`）。
  - `K605`: `ModeApply` で許容された非活性バリアント葉の残留通知（非 `Blocker`、`nextAction = prune`）。
- **JSON 出力スキーマの加法的互換性（`cli/schema.go`）**:
  - `SchemaVersion` は **`"1"`** を維持し、既存フィールドの型・意味および `DiagnosticView`（`code`, `path`, `reason`, `nextAction`）の構造は変更しない。
  - 以下の加法的フィールドのみをすべて `omitempty` 付きで追加する（スキーマ未設定時または該当値なし時は出力から省略される）。
    - ドキュメント直下（`PlanDocument` / `CommandDocument`）: `schema`（`{ "id": "...", "version": "..." }`、`(*Schema).ID()` / `(*Schema).Version()` 由来）。
    - `NormalExecutionView`（`CommandDocument` の `normalExecution`、および `PlanDocument` の `plans.apply.normalExecution` / `plans.prune.normalExecution`）: `inactiveVariantFields`（`[]string`、許容された非活性バリアント葉の正準 `/` パス一覧）。なお、通常実行（`CommandDocument` の `normalExecution`）では、バッチが実際に `Applied` になった場合にのみ出力する（`NotApplied` やブロック時には出力しない）。
    - `ExplanationView`（`explanation`）: `inactiveVariant`（`bool`）および `schemaDefault`（`string`）。
- **MCP インターフェースの不変性（`mcp/tools.go`、`mcp/server.go`）**:
  - [[0005]] §1 の6ツール（`kisage_plan` / `kisage_explain` / `kisage_apply` / `kisage_prune` / `kisage_adopt` / `kisage_release`）に**新しいツールも新しい引数も追加しない**。スキーマ診断と加法的 JSON フィールドは既存の `structuredContent` および JSON テキスト応答で返却する。

### 6. `lkal.ValueHint` 差分テスト（DRT / Fuzz）と `examples/healthcheck` のコンシューマ検証

- **葉値バリデータの継続的差分検証（`model/value_hint_drt_test.go`）**:
  - kisage の葉値検証・正規化（`model/value.go` の `ValidateAndNormalizeLeaf`）と LKAL v0.4.0 の `lkal.ValueHint`（`github.com/Kaikei-e/LKAL@v0.4.0` の [`path.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/path.go)）および `(*lkal.File).Set` / `Get` による正規化結果との一致を、`model/value_hint_drt_test.go` の決定論的テーブルテスト（`TestValidateLeafAgreesWithLKALValueHint`）、意図的差異テスト（`TestValidateLeafRejectsRecordWhileValueHintAccepts`：kisage は葉のみ受理し `lkal.Record` を拒否する）、および Go ファズテスト（`FuzzValidateLeafAgreesWithLKAL`）で継続的に検査する。
- **コンシューマ側スキーマ検証の作例（`examples/healthcheck`）**:
  - `examples/healthcheck/config.schema.lkal`（`lkal-schema = "0.3"`、`id = "kisage/examples/healthcheck/config"`、`version = "0.1.0"`）を `examples/healthcheck/main.go` へ `//go:embed` で埋め込み、`schema.Compile` で1回コンパイルして `parseConfig` 内で `configSchema.Validate(f)` を実行する。
  - これにより、ホスト束縛のオプトイン検証だけでなく、対象設定を読み込むアプリケーション（コンシューマ）側でも同じ LKAL 0.3 スキーマ検証を適用できる責務分離を具体例として示す。なお同スキーマでは `kisage prune` が残す空エンドポイント `Record`（[[0001]] §4）を許容するため `url` / `status` を任意フィールドとし、非空エンドポイントの組検査と RFC 3986 URL 検査を Go 側に残している。

### 7. Lean 4 形式モデルと 60 反例ゲートの不変性

- `Kisage/Model.lean`・`Kisage/Plan.lean`・`Kisage/Theorems.lean`・`Kisage/Protocol.lean`・`Kisage/Convergence.lean`・`Kisage/DRT.lean` の Lean 4 モデルおよび `docs/samples/required-counterexamples.md` の60件の必須反例ゲート（[[0005]] §3〜§4）は変更しない。
- **不変性が保たれる根拠**:
  1. **スキーマ未設定時の同一性**: `schemaFile` を設定しない場合、すべての計画・適用・回復・出力の振る舞いは従来と完全に同一であり、安全性11定理・プロトコル帰納的不変条件・Lean/Go DRT（1,728 ケース）・60反例スイートの適合性はそのまま維持される。
  2. **スキーマ設定時の単調な遮断追加**: スキーマ検証が行うのは、環境変更バッチに対して `K104`（`plan` 全件抑止）または `ReceiptNotApplied`（Provider 適用前拒否）という**追加の遮断のみ**である。書き込み対象集合 $M_A(d, \sigma)$、必要 `Scope` 権限、`Origin` 遷移規則、`Apply`/`Prune` の責務分離、`Unknown` 非変更、ドリフト非上書き、および `Match_A(d)` の不動点性を一切広げない。

## 根拠（調査結果・出典）

1. **内部不変条件（Policy と Mechanism の分離・第3層信頼境界）**:
   `docs/PRINCIPLE.md` §1.2 は「宣言の業務的正しさの検査は kisage 本体の責務ではない」と定め、[[0002]] §4 は Actor・Resource・Scope・信頼設定の注入元をホスト保護領域（第3層）に限定している。スキーマをホスト運用者が `host.json` に束縛するポリシーとし、LKAL `schema` を検証機構として切り離すことで、kisage コアをポリシー非依存のまま保ちつつ、信頼境界を破らずに運用者が望むスキーマ制約を適用できる。
2. **内部不変条件（Frame Condition・`Origin = Created`・`Apply`/`Prune` 分離・非隔離境界）**:
   - [[0001]] §4 と [[0002]] §2 は「変更対象葉以外の既存葉を保存し、空 `Record` を自動清掃せず、`Origin = Created` は自 Actor の明示宣言に基づく `Absent → Present` 作成のみに限る」と定める。この不変条件から、`Complete` のデフォルト値を対象へ書き込まない設計（§4）および `ModePrune` で空 `Record` を自動削除せずブロック＋ガイダンスとする設計（§3）が一意に導かれる。
   - [[0003]] §1 は `Apply` による環境削除を禁止し、`Prune` による作成・更新を禁止する。したがって、弁別子切替時の2段階遷移（`apply → prune`）をデッドロックさせないためには、`ModeApply` で「`InactiveVariantFields` かつ自所有 `K604`」の葉に限って as-if-pruned クローン上で検証しつつ実ファイルからは削除しない協調が必要となる。
   - [[0004]] §2 は Provider 契約違反（`K501`）と Resource 隔離（`K503`）を「`Applied` 後のロック内再観測で契約違反が判明した異常」に限定している。rename 前のスキーマ検証失敗は環境変更ゼロの事前条件不一致であり、`ReceiptNotApplied` とすることで不必要な隔離と運用停止を防ぐ。
3. **LKAL v0.4.0 実装の検証済み事実（一次ソース）**:
   - `github.com/Kaikei-e/LKAL@v0.4.0` [`CHANGELOG.md`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/CHANGELOG.md): v0.2.0（2026-11-21）で `schema` パッケージ・`Error.Path`・`(*File).Locate` を追加、v0.3.0（2026-12-06）でスキーマ言語 `"0.3"` と `L511`・`L512` を追加、v0.4.0（2026-12-09）で `(*Schema).InactiveVariantFields` を追加し、データ文書 `@lkal "0.1"` およびコア `Parse`/`Format`/`Equal`/`JSON` 互換性を維持。
   - `github.com/Kaikei-e/LKAL@v0.4.0` [`schema/errors.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/errors.go): `const maxErrors = 20` により `sortErrors` が検証エラーを 20 件で打ち切る。また `L503` は未知フィールド・`reserved` フィールド・非選択バリアントフィールドで共有される（[`schema/validate.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/validate.go) の `validateRecord`）。
   - `github.com/Kaikei-e/LKAL@v0.4.0` [`schema/inactive.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/inactive.go) および [`docs/ADR/0016-expose-a-read-only-query-for-fields-that-the-resolved-variant-chain-does-not-permit.md`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/docs/ADR/0016-expose-a-read-only-query-for-fields-that-the-resolved-variant-chain-does-not-permit.md)（LKAL ADR 0016）: `(*Schema).InactiveVariantFields` は `Validate` と同一の `resolveVariantChain` / `lookupEffectiveField` / `classifyUndeclaredVariantField` を用い、20 件上限なしで正準 `/` パスの辞書順スライスを非破壊に返す（デフォルト非割り当て、報告した非活性フィールド内部へは降下しない）。
   - `github.com/Kaikei-e/LKAL@v0.4.0` [`schema/complete.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/complete.go): `(*Schema).Complete` は既存レコードにのみデフォルトを補完し、欠落親レコードの生成も非選択バリアントの除去も行わず、入力を破壊しない。
   - `github.com/Kaikei-e/LKAL@v0.4.0` [`errors.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/errors.go)・[`locate.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/locate.go)・[`path.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/path.go): `Error.Path`、`ErrorList`、`(*File).Locate`、`lkal.ValueHint` の公開契約（LKAL ADR 0011・ADR 0012・ADR 0015）。
4. **kisage 実装上の確認箇所**:
   - `go.mod`（`github.com/Kaikei-e/LKAL v0.4.0`・既存の `go 1.27.4` 固定を維持）、`model/value.go`・`model/value_hint_drt_test.go`（`lkal.ValueHint` DRT / Fuzz）、`examples/healthcheck/config.schema.lkal`・`examples/healthcheck/main.go`（コンシューマ側埋め込み LKAL 0.3 スキーマ検証）。
   - `host/config.go`（`ResourceConfig`・`LoadConfig`・`Open`）、`provider/lkal_file_provider.go`・`provider/lkal_batch.go`・`provider/lkal_file_replace.go`、`plan/pipeline.go`・`plan/gate.go`・`plan/explain.go`・`plan/select_mode.go`、`protocol/stages.go`・`protocol/reconcile_stages.go`・`protocol/summary.go`、`cli/schema.go`・`cli/aggregate.go`・`cli/exitcode.go`、`mcp/tools.go`・`mcp/server.go`。

## 検討した代替案

- **A. 宣言ファイル・CLI フラグ・MCP ツール引数からスキーマパスを指定できるようにする**:
  不採用。信頼されないエージェントや宣言編集者が緩いスキーマへの差し替えや検証の迂回を行えてしまい、[[0002]] §4 の第3層信頼境界（Resource・Scope・ポリシーはホスト保護設定が束縛する）に反するため。
- **B. `(*Schema).Complete` が補完したデフォルト値を `apply` 時に対象ファイルへ書き込む**:
  不採用。宣言 $D$ に含まれない未宣言葉を対象ファイルへ書き込むことになり、Frame Condition（[[0001]] §4）と Logical Frame（$M_A(d, \sigma)$ 内への限定、[[0002]] §4）を破る。さらに利用者が明示宣言していない葉に `Origin = Created`（将来の自動削除権）が付与される危険があるため。
- **C. 弁別子切替時に `apply` が旧バリアントの退役フィールドを直接削除する**:
  不採用。作成・更新（`apply`）と削除（`prune`）を分離する [[0003]] §1 の中核不変条件と `Plan` の安全性定理3（保守的削除、[[0005]] §3.1）を破り、弁別子の誤編集時に `apply` 1回で既存データを消去するリスクを生むため。
- **D. `Validate` / `ValidateValue` が返した `*lkal.ErrorList` から許容対象の `L503` エラーを事後フィルタする**:
  不採用。LKAL の検証器は `maxErrors = 20` でエラーを打ち切る（`github.com/Kaikei-e/LKAL@v0.4.0` の [`schema/errors.go`](https://github.com/Kaikei-e/LKAL/blob/v0.4.0/schema/errors.go)）。許容すべき旧バリアント葉が多数ある場合、20 件の枠がそれらで埋まって後続の真のスキーマ違反（型不一致や必須欠落等）が切り捨てられ、事後フィルタによって違反なしと誤判定する恐れがあるため。事前に許容葉を除いた as-if-pruned クローンを検証する方が構造的に安全である。
- **E. `DiagnosticView`（`cli/schema.go`）の JSON スキーマに `line` / `col` フィールドを新規追加する**:
  不採用。[[0005]] §2 が固定した `DiagnosticView` 契約の拡張・スキーマ見直しが必要になる上、`ValidateValue` のように位置を持たないエラーでは空値処理が増える。現段階では `Reason` の接頭辞 `"[<Lxxx> at <file>:<line>:<col>]"` / `"[<Lxxx> at <line>:<col>]"` / `"[<Lxxx>]"` で位置と LKAL コードを十分に表現でき、既存の `schemaVersion: "1"` 契約を維持できるため。
- **F. 長時間稼働する `kisage mcp` プロセス内で `schemaFile` の変更をホットリロードする**:
  不採用。`HostEnvironment` およびコンパイル済み `*schema.Schema` のプロセス内不変性を損ない、実行途中でのポリシー切替やファイル再検査の競合面を増やす。`host.json` と同じく、スキーマ変更時は `kisage mcp` の再起動を要求する方が単純かつ監査可能であるため。

## 影響とトレードオフ

- **得るもの**:
  - ホスト運用者が保護された `host.json` に LKAL 0.2 / 0.3 スキーマを束縛するだけで、`plan` の早期検出と `ApplyBatch` の rename 前権威検証の双方で、不正な設定ファイルが実環境へ書き込まれる前に確実に遮断（`K104` / `ReceiptNotApplied`）できる。
  - LKAL 0.3 の `discriminator` / `variant` を用いる設定でも、`apply`（`K605` 通知）→ `prune` の正規2段階手順で安全にバリアントを切り替えられ、`Apply`/`Prune` 分離と20件エラー上限の落とし穴を同時に回避できる。
  - パースおよびスキーマ検証のすべての経路で `*lkal.ErrorList` が1エラー1診断へ展開され、`Path`・`[<Lxxx> at <file>:<line>:<col>]`（または `[<Lxxx> at <line>:<col>]` / `[<Lxxx>]`）・`NextAction`（`Hint`）が機械判読可能になる。
  - `schemaVersion: "1"` の既存 JSON 出力、MCP の6ツール、および Lean 4 証明と 60 反例ゲートを破壊せずに導入できる。
  - `model/value_hint_drt_test.go` の DRT / Fuzz により kisage の葉値バリデータと `lkal.ValueHint` の乖離を継続的に防止でき、`examples/healthcheck` がコンシューマ側スキーマ検証の実装指針となる。
- **失うもの・引き受けるリスク**:
  - **Record 型の旧バリアントフィールドを含む弁別子切替はブロックされる**: `InactiveVariantFields` が返すパスがサブ `Record` キーである場合、`prune` は葉しか削除できず空 `Record` が残る（[[0001]] §4）ため、`ModeApply` でも許容せず `K104` でブロックする。このケースは信頼された管理手順による手動整理を必要とする。
  - **既存の違反を含む対象ファイルへの後続 `Set` は `K104` で停止する（フェイルクローズ）**: スキーマ束縛前や外部編集で既にスキーマ違反を抱えている対象ファイルに対し、無関係な葉の `Set` を行おうとすると、変更後ファイル全体の検証により既存の違反が `K104` として顕在化しバッチがブロックされる。意図的なフェイルクローズだが、導入時には対象ファイルの事前適合が必要となる。
  - **スキーマ更新には `kisage mcp` の再起動が必要**: 起動時に1回だけコンパイルして不変保持するため、`schemaFile` の内容を更新した後は常駐する `kisage mcp` プロセスを再起動しなければならない。
  - **パースエラー出力の診断件数・形式が変化する**: 宣言や対象ファイルの LKAL パース失敗時、単一文字列に畳み込まれていた `*lkal.ErrorList` が1エラー1診断（`Reason` に `[<Lxxx> at <file>:<line>:<col>]` / `[<Lxxx> at <line>:<col>]` / `[<Lxxx>]` 接頭辞付き）へ展開されるため、パースエラー時の診断配列長を常に 1 と仮定する呼び出し側・テストは更新が必要になる。

## 関連ADR

- [[0001]]: 葉パス射影・観測直和型（`Unknown` / `Opaque`）・空 `Record` 非清掃規則・Frame Condition を前提とする。`plan` 早期検証の `Opaque`/`Unknown` 時スキップ、`Complete` デフォルトの非書き込み、および `ModePrune` で空 `Record` 残留時の非自動清掃と `K104` ガイダンスが [[0001]] §2〜§4 に依存する。
- [[0002]]: 第3層信頼境界（信頼の根）、`Origin = Created` の履歴不変条件、および $M_A(d, \sigma)$ の論理フレームを前提とする。`schemaFile` を `host.json` のみに束縛する決定（§1）および `Complete` デフォルトの非書き込み（§4）が [[0002]] §2・§4 に依存する。
- [[0003]]: 純粋計画関数 `Plan` の5段階パイプライン、`Apply`/`Prune` 分離、全件可否ゲート、および `PruneRequired`（`K604`）分類を前提とする。`plan` 内の `K104` による全件抑止（§2）および `ModeApply` の `InactiveVariantFields` × `K604` 協調・`K605` 通知（§3）が [[0003]] §1〜§2 に依存する。
- [[0004]]: 7段階バッチ永続化手順、rename 前の `ReceiptNotApplied` による `Pending` 巻き戻し、契約違反（`K501`）・Resource 隔離（`K503`）の境界、および Linux ローカルファイル保護検査を前提とする。`schemaFile` の保護読込（§1）および Provider rename 前検証の `NotApplied` 返却・非隔離保証（§2）が [[0004]] §2・§5 に依存する。
- [[0005]]: CLI / MCP の6操作、終了コード規約（`0`/`1`/`2`/`64`）、JSON 出力スキーマ（`schemaVersion: "1"`）と `summary.execution` 集約表、診断コード体系、Lean 4 形式検証、60反例スイート、および Phase 0 決定事項「依存実装」を前提とする。`K103`/`K104`/`K605` の追加、加法的 JSON 拡張、MCP 非変更、Lean/60反例ゲートの不変性、および `LKAL v0.4.0` タグ固定による Phase 0「依存実装」の前進が [[0005]] §1〜§4 に依存する。
