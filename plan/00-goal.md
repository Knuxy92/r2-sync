# 00 — Goal

## Goal
แอป TUI ตัวเดียว (single binary) ใช้กด Push / Pull / Diff ไฟล์ configuration
ระหว่างเครื่องนี้กับ Cloudflare R2 bucket เดียว เปลี่ยนเครื่องแล้ว pull ลง
เครื่องใหม่ได้ตรงกันโดยไม่ต้องใช้ git

## Scope — In (MVP) [revise หลังเจ้าของอนุมัติ รอบ 0]
Sync roots เริ่มต้น 2 roots แยกโฟลเดอร์ใน bucket ชัดเจน:

| Root | Local path | Remote prefix ใน bucket |
| --- | --- | --- |
| skills | `~/.agents/skills` (ทั้งโฟลเดอร์ สกิลทั้งหมด) | `Skills/` |
| config | `~/.config/opencode/` เฉพาะ 2 ไฟล์: `AGENTS.md`, `opencode.jsonc` | `Config/` |

- Windows: `~/.agents` = `C:\\Users\\<user>\\.agents`, `~/.config/opencode` =
  `C:\\Users\\<user>\\.config\\opencode` (ยืนยันแล้วว่าอยู่จริงในเครื่องนี้)
  Linux ใช้ `~` เดียวกันด้วย `os.UserHomeDir()` + relative path
- เทียบสถานะด้วย SHA-256 hash: synced / ไฟล์ต่างกัน / local-only / remote-only
- Push อัปโหลดเฉพาะ object ที่ remote ยังไม่มี (content-addressed แยกตาม prefix:
  `Skills/objects/<sha256>`, `Config/objects/<sha256>`)
- ไฟล์อื่นใน `~/.config/opencode/` ที่ไม่ได้อยู่ใน include list จะไม่ถูก sync
- `.env` ของแอปเองและไฟล์ต้องห้าม (ดู exclusion) ไม่มีวันถูก sync ขึ้น R2
- รันได้บน Windows และ Linux จาก binary เดียวต่อ OS (build ข้ามเครื่องในเครื่องพัฒนา)

## Scope — Out (MVP)
- เข้ารหัสไฟล์ก่อนอัปโหลด (R2 เป็น bucket ส่วนตัว; กันด้วย exclusion + ห้ามมี secrets ใน root ที่ sync)
- ลบไฟล์ฝั่ง remote/local อัตโนมัติ (diff แสดงรายการลบไว้ดูอย่างเดียว, ไม่ลบใน MVP)
- Watch/daemon sync อัตโนมัติ, git integration, GUI, macOS (อาจใช้ได้แต่ไม่ test ใน MVP)
- Version history / rollback snapshot (ต่อยอดได้รอบหลัง: เก็บ manifest เวอร์ชันเวลาไว้)
- สร้าง bucket เองโดยอัตโนมัติ (assumed ว่ามี bucket แล้ว — ขอ approve ก่อนแตะ remote จริง)

## Success Criteria (test ได้ทุกข้อ)
1. `go test ./...` ผ่านใน `Storage-cf/`
2. Build ได้ทั้ง `windows/amd64` และ `linux/amd64` จาก `go build` (GOOS/GOARCH)
3. Smoke test บน prefix ทดสอบ: push จากโฟลเดอร์ทดสอบ -> pull ลงโฟลเดอร์เปล่า
   -> SHA-256 ทุกไฟล์ตรงกัน
4. Push ซ้ำโดยไม่มีอะไรเปลี่ยน -> อัปโหลด 0 ไฟล์
5. ไม่มี `.env` (หรือไฟล์ใน exclusion list) โผล่ใน remote listing;
   root `config` อัปโหลดเฉพาะ `AGENTS.md` + `opencode.jsonc` เท่านั้น
6. ถ้า env key หาย -> error บอกชื่อ key ที่ขาดเท่านั้น ไม่มีค่า secret โผล่ใน output/log

## What Must Not Be Touched
- ค่าใน `Storage-cf/.env` — อ่านเพื่อใช้เท่านั้น ห้าม echo/print/commit/อัปโหลด
- ต้นฉบับจริงใน `~/.agents` และ `~/.config/opencode` ระหว่างพัฒนา/test (ใช้สำเนาใน temp dir เสมอ)
- Object จริงใน R2 นอก prefix ทดสอบ จนกว่าจะถึงขั้น smoke test และได้ approve
- ไฟล์ config ระดับเครื่อง/global นอก `Storage-cf/`
