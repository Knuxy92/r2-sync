# 01 — Current State

## Verified (ตรวจจากเครื่องนี้แล้ว)
- Workspace `Storage-cf/` มีแค่ `.env` ไฟล์เดียว ยังไม่มีโค้ด/git
- `.env` ใน `Storage-cf/` มีครบ 4 keys และมีค่าไม่ว่างทุกตัว (ตรวจเฉพาะชื่อ key/presence
  ไม่ได้แสดงค่าออกมา):
  `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, `R2_BUGET_NAME`, `ACCOUNT_ID`
  - หมายเหตุ: ชื่อ key มี typo จริงในไฟล์คือ `R2_BUGET_NAME` (ไม่ใช่ `R2_BUCKET_NAME`)
    -> โค้ดต้องรองรับทั้งสองชื่อ (alias) กันพลาด
- `~/.agents/skills` มี skill folders ประมาณ 61 รายการ (ต้นทางหลักที่อยาก sync)
- `~/.config/opencode/AGENTS.md` มีอยู่จริง (19,879 bytes) และ
  `~/.config/opencode/opencode.jsonc` มีอยู่จริง (5,574 bytes)
  (ตรวจเฉพาะการมีอยู่/ขนาด ไม่ได้เปิดเนื้อหาในรอบนี้)
- Toolchain: `go version go1.27.5 windows/amd64` พร้อมใช้, `git 2.56.1` พร้อม
- Rust: `rustc` / `cargo` **ยังไม่ติดตั้ง** ในเครื่องนี้ (เจ้าของเลือก Go แล้ว)
- Round 1 done (verified โดย main): module `storage-cf`, `internal/config` โหลด `.env`
  ได้ครบทั้งสองชื่อ bucket, env override, error บอกเฉพาะชื่อ key ที่ขาด, `String()` redact secret,
  default roots ตรงตารางใน 00-goal.md; `go vet` + `go test ./...` ผ่านซ้ำ, ไม่พบค่า secret จริงในโค้ด
- Endpoint string `https://<ACCOUNT_ID>.r2.cloudflarestorage.com` ถูกสร้างในโค้ดแล้ว
  แต่ยัง **ไม่ verified** กับ bucket จริง (รอ Step 3/6)
- R2 S3 endpoint/region ยืนยันผ่าน Context7 แล้ว (2026-12-25):
  `https://<ACCOUNT_ID>.r2.cloudflarestorage.com`, region `auto`;
  เลือก minio-go เป็น client (เบากว่า AWS SDK v2 สำหรับ List/Get/Put) — ดู loop-log "Decision"
- Round 2 done (verified โดย main): `internal/localtree` scan+hash ตรง known vectors,
  exclude `.env`/`.git` ทุกชั้น, include-list ทำงาน, ผลลัพธ์ sorted + slash path เสมอ
- ค้าง unverified: symlink skipping บน Windows (สร้าง symlink ใน test ไม่ได้เพราะสิทธิ์เครื่อง) —
  เช็กซ้ำบน Linux ตอน Step 6
- Round 3 done (verified โดย main): `internal/remote` มี interface/seam จริง 2 adapters
  (Fake + R2/minio-go v7.4.1), sentinel `ErrNotExist`, R2 adapter ยังไม่เคยคุยกับ bucket จริง
  (พฤติกรรมจริงของ R2 — NoSuchKey shape ฯลฯ — ยัง unverified จนถึง Step 6)
- Round 4 done (verified โดย main): `internal/syncengine` — layout
  `<prefix>manifest.json` + `<prefix>objects/<sha256>`, Diff 4 สถานะ, Push/Pull ตรงกฎไม่ลบ,
  Pull verify hash ก่อน rename; ทั้งหมด verified กับ Fake เท่านั้น ยังไม่แตะ R2 จริง
- Round 6 done (verified โดย main): smoke กับ R2 จริงบน `TestSmoke/` prefix ผ่าน 2 รอบ
  (push/pull/hash/cleanup ครบ, ไม่แก้ engine เลย) — `cmd/r2smoke` เก็บไว้รันซ้ำ
- Round 5 done (verified โดย main): `internal/tui` (Bubble Tea v2.4.1 `charm.land` path,
  plain-text, confirm ก่อน push/pull) + `cmd/storage-cf/main.go` หา .env cwd→exe dir;
  build windows+linux exit 0, เทสต์ทั้ง repo ผ่าน (40 PASS / 1 SKIP symlink)
- ข้อจำกัดที่รู้แล้ว: `Result.Written` ฝั่ง Push = 1 (manifest) ไม่ใช่จำนวนไฟล์;
  ไฟล์ synced แต่ object หายจะไม่ถูกซ่อมอัตโนมัติ (ดู loop-log Round 4)
- choose-skills: `check-index.mjs` ฟ้อง STALE (boss-loop, write-thai ไม่ใน index;
  quick-map มีชื่อที่หายไปแล้วหลายตัว) — ไม่ได้ regen ในรอบนี้เพราะนอก scope
  (แตะโฟลเดอร์ skills ระดับเครื่อง) รอเจ้าของสั่งถ้าต้องการ

## Assumed (ยังไม่ verified — ต้องยืนยันตอนลงมือ, ใช้ Context7 ก่อนเขียนโค้ดตาม AGENTS.md)
- R2 S3-compatible endpoint รูปแบบ `https://<ACCOUNT_ID>.r2.cloudflarestorage.com`
  region `auto` ใช้กับ AWS SDK for Go v2 (S3 client) ได้ — ทางเลือกเบากว่า: minio-go
- Bucket ที่ชื่อตรงกับค่าใน `.env` มีอยู่แล้วและ key มีสิทธิ์ List/Put/Get ใน prefix ทดสอบ
- TUI library ฝั่ง Go: Bubble Tea (Charm) เหมาะกับ keyboard-driven list + status
- โครงการ manifest เดียวต่อ prefix (`Skills/manifest.json`, `Config/manifest.json`) ใช้ได้กับ
  use case "เครื่องไหนก็ push ขึ้น canonical เดียว เครื่องใหม่ pull ลง" —
  ถ้าสองเครื่องแก้ไฟล์เดียวกัน เกิด last-push-wins เฉพาะไฟล์ที่ต่างกัน
  (hash compare กันการอัปโหลดซ้ำ แต่ไม่ได้ merge เนื้อหา)

## Design (codebase-design)
Module ที่เสนอ — interface เล็ก, งานหนักซ่อนข้างใน, seam เดียวที่สลับ adapter ได้:

1. **Config Module**
   Interface: โหลดค่าจาก `.env` + env override + alias `R2_BUCKET_NAME`/`R2_BUGET_NAME`
   -> คืนค่า config ที่ validate แล้ว หรือ error บอกชื่อ key ที่ขาด (ไม่ใส่ค่า)
   รวมถึงรายการ roots เริ่มต้น (skills -> `Skills/`, config -> `Config/` พร้อม include list)
2. **LocalTree Module**
   Interface: `Scan(root) -> []Entry{relPath, sha256, size}` เดินไฟล์, hash,
   ข้าม exclusion (`.env`, `.git`, pattern ที่ตั้งค่า) และถ้า root มี include list
   (เช่น config) รับเฉพาะไฟล์ใน list นั้น — path ในระบบใช้ `/` เสมอ (path package)
   แล้วค่อยแปลงเป็น OS path ตอนแตะดิสก์ จะได้ข้าม Windows/Linux ได้
3. **Remote Adapter (seam)**
   Interface เล็ก: `List(prefix)`, `Get(key)`, `Put(key, bytes)`
   Adapter จริง = R2 ผ่าน S3-compatible client; Adapter ทดสอบ = in-memory fake
   (มี 2 adapters = seam จริง)
4. **Sync Engine Module** (ตัวหลักที่ลึกที่สุด)
   Interface: `Diff(local, remote) -> Plan`, `Push(plan)`, `Pull(plan)`
   ซ่อนข้างใน: รูปแบบ manifest ต่อ prefix, content-addressed object key
   `objects/<sha256>` ใต้ prefix ของตัวเอง, การเทียบ hash
   กฎ MVP: ไม่ลบอะไรเลยทั้งสองฝั่ง — diff รายงานลบไว้เฉย ๆ
5. **TUI Module**
   Interface กับผู้ใช้: รายการไฟล์ + สถานะจาก Sync Engine แยกตาม root/prefix,
   keys: `p` push / `P` pull / `d` diff / `r` refresh / `q` quit,
   ต้องยืนยันก่อน apply ทุกครั้ง
   TUI ไม่แตะ R2/ไฟล์เองตรง ๆ เรียก Sync Engine อย่างเดียว (interface = test surface)

## Risks / Rollback
- เสี่ยง: คีย์ R2 หลุดผ่าน log/output — กันด้วย: error ห้ามแนบค่า, test เช็ค output ไม่มี secret,
  `.env` ถูก exclude จากทุก root ที่ sync เสมอ (hard-coded ใน LocalTree)
- เสี่ยงเฉพาะ root `config`: `opencode.jsonc` และ `AGENTS.md` เป็นไฟล์ที่เจ้าของสั่งให้ sync
  เองโดยตรงรอบนี้ แต่เนื้อหาอาจมี credential จริงปนอยู่ (ยังไม่ได้ตรวจเนื้อหา) —
  ก่อน push `Config/` จริงครั้งแรก (Step 6) เจ้าของต้องตรวจไฟล์ด้วยตัวเองก่อนว่าไม่มี secret
  ค้างอยู่ (ขั้นตอนนี้ต้องให้ผู้ใช้ทำเอง) และผล push จริงต้องขอ approve แยกอีกครั้ง
- เสี่ยง: Pull ทับไฟล์เครื่องใหม่โดยไม่ตั้งใจ — TUI ต้องแสดง diff และยืนยันก่อน apply;
  MVP ไม่ลบไฟล์ใด ๆ rollback = push กลับจากอีกเครื่อง/ต้นฉบับยังมีอยู่
- เสี่ยง: สองเครื่อง push ชนกัน — MVP ยอมรับ last-push-wins รายไฟล์, บันทึกไว้ใน plan
- Rollback โค้ด: ยังไม่มี git ใน workspace — ถ้าต้องการ checkpoint ให้ `git init` เป็นขั้นแยก
  ต้องขอ approve ก่อน (เจ้าของบอกว่าเลิกใช้ git เพราะยุ่งยาก จึงไม่ตั้งเป็น default)
- Step 9 DONE (Round 11-13b): TUI tree ตัวจริง (tuishell + Backend seam, progress/esc/subset,
  manifest ไม่หลุดเมื่อส่ง subset) + config.yaml custom roots + Home probe สถานะ/last sync จริง;
  internal/tui เดิมถูกลบแล้ว cmd/storage-cf ใช้ tuishell; พฤติกรรม List/LastModified บน R2 จริงยัง unverified
