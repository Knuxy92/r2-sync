# Loop Log

## Round 0 — 2026-12-25
Step: วางแผน (boss-loop) — สำรวจ workspace, .env key presence (ไม่แสดงค่า),
toolchain และ skills triage
Result: PASS (เฉพาะขั้นวางแผน — รอเจ้าของ approve ก่อน Round 1)
Evidence:
- Storage-cf/ มีเฉพาะ .env; keys ครบ 4 ตัวตามชื่อใน 01-current-state.md
- go1.27.5 windows/amd64 พร้อม; rustc/cargo ไม่พบในเครื่องนี้
- ~/.agents/skills มีประมาณ 61 รายการ
- check-index.mjs ของ choose-skills = STALE (ไม่ได้แก้ในรอบนี้ นอก scope)
Learned: ชื่อ key ใน .env คือ R2_BUGET_NAME (typo) ต้อง alias ทั้งสองชื่อ;
Go ใช้ได้ทันทีโดยไม่ต้องติดตั้งอะไรเพิ่ม ต่างจาก Rust ที่ต้องลง toolchain
Next: เจ้าของอนุมัติ plan + ตอบ 2 คำถามใน 02-next-plan.md แล้วเริ่ม Round 1 (scaffold + config)

## Approval — 2026-12-25 (หลัง Round 0)
Step: เจ้าของอนุมัติผ่าน question tool
Result: PASS — แก้ scope ตามคำตอบก่อนเริ่มงาน
Evidence:
- ภาษา: Go (ตาม plan)
- Roots: ~/.agents/skills -> Skills/ ใน bucket;
  ~/.config/opencode/AGENTS.md และ opencode.jsonc -> Config/ ใน bucket (เฉพาะ 2 ไฟล์นี้)
- ตรวจแล้วสองไฟล์ config มีอยู่จริงบนเครื่องนี้ (AGENTS.md 19,879 bytes, opencode.jsonc 5,574 bytes;
  ตรวจเฉพาะขนาด ไม่แสดงเนื้อหา)
Learned: LocalTree ต้องรองรับทั้งโฟลเดอร์เต็มและโฟลเดอร์แบบ include-list (เฉพาะไฟล์ที่ระบุ);
เนื้อหาไฟล์ config อาจมี credential ปน — กันไว้เป็นเงื่อนไขก่อน push จริงใน Step 6
Next: Round 1 — scaffold + Config Module (ตาม 02-next-plan.md ที่แก้แล้ว)

## Round 1 — 2026-12-25
Step: Scaffold Go module + Config Module (config.go: .env load, env override,
alias R2_BUCKET_NAME/R2_BUGET_NAME, redacted String(), Endpoint(), default roots)
Result: PASS
Evidence:
- Subagent: go vet ./... exit 0; go test -count=1 ./... PASS
  (TestLoadFromFileBothBucketSpellings, TestEnvOverridesFile,
   TestEnvAliasBucketAndMissingFile, TestMissingKeysErrorNamesOnly x3,
   TestMissingFileAndEnvNamesAllKeys, TestParseQuotedExportAndComments,
   TestDefaultRootsData); go build placeholder OK
- Main re-verified: อ่าน config.go/config_test.go/main.go/go.mod/.gitignore ครบ;
  รัน go vet + go test ซ้ำ exit 0; สแกนไฟล์โค้ดเทียบค่าจริงใน .env แบบไม่แสดงค่า -> ไม่พบ leak
- Tests ใช้ค่า dummy ใน temp fixtures เท่านั้น ไม่แตะ .env จริง/R2/network
Learned: Bucket precedence = env canonical > env alias > file canonical > file alias;
error เมื่อ bucket หายอ้างชื่อ canonical R2_BUCKET_NAME ชื่อเดียว
Next: Round 2 — LocalTree Module (scan + SHA-256 + exclusion + include-list)

## Round 2 — 2026-12-25
Step: LocalTree Module (internal/localtree: Scan, SHA-256 streaming, exclusion, include-list)
Result: PASS (มี sub-item unverified 1 รายการ ด้านล่าง)
Evidence:
- Subagent: gofmt clean; go vet ./... exit 0; go test -count=1 ./... PASS ทุก package
- Main re-verified: อ่าน localtree.go + localtree_test.go ครบ, รัน gofmt -l (ว่าง),
  go vet exit 0, go test -v ./internal/localtree ซ้ำ: ผ่าน 7 tests
  (known hash vectors, exclude .env/.git ทุกชั้น, include-list, missing include error,
  empty folder, sorted, RootsForHome wiring) — TestScanSkipsSymlinks = SKIP บน Windows
  (ไม่มีสิทธิ์สร้าง symlink: "A required privilege is not held by the client")
- โค้ดใช้ Mode().IsRegular() ผ่าน DirEntry.Info() (บอกลักษณะของลิงก์เอง ไม่ตามลิงก์)
  แต่ runtime behavior ยัง unverified บนเครื่องนี้ -> ตรวจซ้ำบน Linux ตอน Step 6
Learned: .env ถูก exclude แม้จะอยู่ใน Include list (ตั้งใจ, hard rule);
ไฟล์ปกติชื่อ .git ก็ถูก exclude ด้วย
Next: Round 3 — Remote Adapter (interface + fake + R2/minio-go adapter, ยังไม่แตะ bucket จริง)

## Decision — 2026-12-25 (pre-Round 3, Context7 verified)
Step: เลือก S3-compatible client ฝั่ง Go จาก docs ปัจจุบัน ไม่ใช่จาก memory
Result: PASS
Evidence:
- Cloudflare R2 docs (Context7 /websites/developers_cloudflare_r2): endpoint
  https://<ACCOUNT_ID>.r2.cloudflarestorage.com, region "auto" (จำเป็นต่อ SDK, R2 ไม่ใช้จริง),
  ใช้ Access Key ID / Secret Access Key
- minio-go docs (Context7 /minio/minio-go): minio.New(endpoint แบบไม่มี scheme,
  &minio.Options{Creds: credentials.NewStaticV4(...), Secure: true, Region: ...});
  ListObjects คืน channel ต้อง drain ให้จบ, error ต่อชิ้นโผล่ที่ ObjectInfo.Err
- ทางเลือก AWS SDK for Go v2 ก็มีตัวอย่าง R2 ทางการ แต่ dependency tree หนักกว่า
  สำหรับงาน List/Get/Put สามแบบนี้ จึงเลือก minio-go (subagent ยืนยัน signature จริงด้วย go doc ก่อนใช้)
Learned: Adapter จะแปลง Config.Endpoint() แบบตัด scheme เป็น host ให้ minio.New
และ map missing-key error เป็น sentinel กลางเพื่อให้ Sync Engine แยก "ไม่มี manifest" ได้
Next: Round 3 ตาม brief

## Round 3 — 2026-12-25
Step: Remote Adapter (internal/remote: interface List/Get/Put, Fake, R2/minio-go v7.4.1)
Result: PASS
Evidence:
- Subagent: go doc ยืนยัน signature PutObject/GetObject/StatObject/ListObjects/New จริงก่อนใช้;
  gofmt -l ว่าง; go vet ./... exit 0; go test -count=1 ./... ผ่านทุก package (remote 7/7)
- Main re-verified: อ่าน remote.go/fake.go/r2.go/remote_test.go/go.mod ครบ;
  รัน gofmt/vet/test ซ้ำ exit 0; go.mod มี minio-go เป็น direct dependency เดียว
- R2.Get ใช้ StatObject ก่อนเพื่อให้ missing-key โผล่ทันทีและ map เป็น ErrNotExist
  (minio NoSuchKey หรือ bare HTTP 404); List drain channel จนจบแม้เจอ error;
  NewR2 ไม่ dial เครือข่ายตอน construct; error ไม่ใส่ค่า credential
Learned: Fake.Get คืนสำเนาอิสระทุกครั้ง (tests ยืนยัน), missing -> errors.Is ErrNotExist
Next: Round 4 — Sync Engine (Diff/Push/Pull + manifest ต่อ prefix)

## Round 4 — 2026-12-25
Step: Sync Engine (internal/syncengine: manifest ต่อ prefix, Diff, Push, Pull)
Result: PASS (มีข้อจำกัดที่บันทึกไว้ด้านล่าง)
Evidence:
- Subagent: gofmt clean; go vet ./... exit 0; go test ./... ผ่านทุก package;
  syncengine 11/11 (diff empty, push->synced, repush 0 uploads, changed file 1 upload,
  pull restore + preserve local-only, remote-only preserved, corrupt manifest error,
  missing object pull/push error + manifest ไม่ถูกทับ, prefix isolation, pull differs overwrite,
  push changed-since-scan error)
- Main re-verified: อ่าน syncengine.go + test ครบ, รัน gofmt/vet/test ซ้ำ exit 0 ทุก package
- Layout จริง: <prefix>manifest.json + <prefix>objects/<sha256> ตาม plan;
  Pull verify hash ระหว่าง stream ลง temp แล้ว rename (มี fallback บน Windows, เทสต์ผ่าน)
Learned / ข้อจำกัด MVP:
- Result.Written ฝั่ง Push = 1 หมายถึง manifest write (documented ในโค้ด) — TUI ต้องแสดง
  Uploaded/Downloaded เป็นหลัก ห้ามใช้ Written ฝั่ง Push เป็นจำนวนไฟล์
- เคสขอบ: ไฟล์สถานะ synced แต่ object หายใน remote (manifest ชี้ไป object ที่ไม่มี) —
  Push/Pull ไม่ซ่อมเองเพราะแตะเฉพาะ local-only/differs/remote-only; TUI ต้องแสดง marker เตือน
  (RemoteObjectMissing) และรอบซ่อมเป็นงานแยกถ้าต้องการ
Next: Round 5 — TUI (Bubble Tea stable, hand-rolled viewport, confirm ก่อน apply)

## Round 5 — 2026-12-25
Step: TUI (internal/tui + cmd/storage-cf/main.go)
Result: PASS
Evidence:
- Subagent: tui 8/8 (initial load, p->n ไม่แตะ remote, p->y push+synced, pull restore+preserve,
  q=Quit, tab สลับ root, nothing-to-do, cursor) รวมทั้ง repo PASS 40 / SKIP 1 (symlink เดิม)
- Main re-verified: อ่าน tui.go/main.go/go.mod ครบ; gofmt -l ว่าง; go vet exit 0;
  go test -count=1 ./... ผ่านทุก package; build linux/amd64 + windows/amd64 exit 0 ทั้งคู่
- Library: charm.land/bubbletea/v2 v2.4.1 (stable ล่าสุด ไม่ใช่ beta; module path จริงคือ
  charm.land ไม่ใช่ github.com/charmbracelet); v1.3.11 ลองแล้วพังที่ x/ansi ชนกับ minio-go
  จึงตกไป v2 ตามกฎ stable ล่าสุด — x/ansi ขยับเป็น v0.12.0 (transitive) ต้องจับตาใน Step 6
  ว่า minio-go ยังคุยกับ R2 จริงได้ปกติ
- Engine signature จริงคือ Push/Pull(ctx, plan) — TUI ใช้ตามนั้น ไม่ได้แก้ engine
- nit เล็ก (ไม่บล็อก): comment ใน tui.go เขียนว่า "v1 Model interface" ทั้งที่เป็น v2
Learned:
- TUI เรียก engine อย่างเดียว (Scan เตรียม local list ให้ Diff) ตาม design; confirm gate
  ทำงานก่อน apply ทุกครั้ง; RemoteObjectMissing แสดง marker MISSING-OBJ
UNVERIFIED: rendering บน terminal จริง; key จริงบน terminal (shift+tab/Shift+p) —
  เทสต์ใช้ synthetic KeyPressMsg; พฤติกรรม TUI กับ R2 จริงยังไม่เคยรัน
Next: Step 6 — cross-compile เช็คแล้วฝั่ง build; เหลือ smoke กับ R2 จริงบน TEST prefix
  เท่านั้น ต้องขออนุมัติแยก + ผู้ใช้ตรวจ opencode.jsonc/AGENTS.md ว่ามี secret จริงก่อน Push Config/

## Approval (Step 6) — 2026-12-25
ผู้ใช้ตอบ question tool: "TEST prefix เท่านั้น (Recommended)"
ขอบเขตที่อนุมัติ: smoke Push/Pull เฉพาะ prefix ทดสอบชั่วคราว (ขึ้นต้น TestSmoke/) +
temp dir เท่านั้น ไม่แตะ Skills/ หรือ Config/ จริง ไม่ push ไฟล์ config จริงรอบนี้
(การ push Config/ จริงต้องให้ผู้ใช้ตรวจ AGENTS.md/opencode.jsonc หา secret เองก่อน + อนุมัติแยกอีกครั้ง)

## Round 6 — 2026-12-25
Step: Real-R2 smoke บน TEST prefix (cmd/r2smoke)
Result: PASS
Evidence:
- Subagent รันจริง 1 รอบ exit 0: push1 uploaded=3, push2 uploaded=0, pull downloaded=3,
  verify 3/3 hash match, cleanup removed=4 remaining=0
- Main re-verified: อ่าน cmd/r2smoke/main.go ครบ (prefix guard TestSmoke/, sanitize error,
  ไม่พิมพ์ bucket/endpoint/credential), build+รันซ้ำเอง exit 0 ผลตรงกันทุกขั้น, cleanup remaining=0,
  ไม่มี binary ค้างใน repo; gofmt/vet/test ผ่านทุก package
- ไม่ต้องแก้ engine/adapter เดิมเลย: minio-go v7.4.1 + x/ansi v0.12.0 (จาก Round 5) คุย R2 จริงได้ปกติ
Learned: พฤติกรรม R2 จริง (endpoint/region auto/List/Get/Put) ตรงกับที่ adapter คาด — ปิดความเสี่ยงหลักของ Step 3
UNVERIFIED: Linux runtime จริง (build อย่างเดียว), TUI rendering/key บน terminal จริง,
TUI ต่อ R2 แบบ interactive, symlink skip บน Linux, Push Config//Skills/ จริง (นอก scope อนุมัติรอบนี้)
Next: Step 7 — ปิดงาน (สรุปใน usage.md + ประเมิน Success Criteria ด้านล่าง)

## Round 7 (Step 7 close-out) — 2026-12-25
ทำโดย main: เขียน plan/usage.md, ประเมิน Success Criteria จาก 00-goal.md
- ข้อ 1 go test ./... ผ่าน: พิสูจน์แล้ว (main รันซ้ำ.Round 6)
- ข้อ 2 build windows+linux: พิสูจน์แล้ว (Round 5 main build exit 0 ทั้งคู่; Round 6 linux ./... exit 0)
- ข้อ 3 smoke push->pull hash ตรง: พิสูจน์แล้วกับ R2 จริง (Round 6, 2 รอบ: subagent + main)
- ข้อ 4 re-push ไม่เปลี่ยน = 0 uploads: พิสูจน์แล้วกับ R2 จริง (push2 uploaded=0 ทั้ง 2 รอบ)
- ข้อ 5 ไม่มี .env/excluded ใน remote + Config มีแค่ 2 ไฟล์: กลไกพิสูจน์แล้วระดับ unit/Fake
  (localtree include-list + hard exclusion, syncengine บน Fake) — ยังไม่พิสูจน์บน bucket จริง
  เพราะ Push ของจริงนอกขอบเขตอนุมัติรอบนี้
- ข้อ 6 error บอกชื่อ key อย่างเดียว ไม่มี secret ใน output: พิสูจน์แล้วระดับเทสต์ config +
  sanitize ใน smoke จริง 2 รอบไม่มีค่าหลุด
สถานะงาน: MVP พร้อมใช้แบบ manual — ขั้นต่อไปถ้าต้องการคือผู้ใช้ตรวจไฟล์ config หา secret เอง
แล้วอนุมัติ Push Config//Skills/ จริงเป็น Step 8
