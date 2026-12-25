# 02 — Next Plan

กฎ boss-loop: ครั้งละ 1 step ต่อ subagent 1 คน (session ใหม่ทุก round),
main ตรวจ evidence เองก่อนไปขั้นถัดไป, append log ทุกครั้ง

การตัดสินใจแล้ว (รอบ 0): ภาษา Go; roots = skills (~/.agents/skills -> `Skills/`)
+ config (~/.config/opencode เฉพาะ AGENTS.md, opencode.jsonc -> `Config/`); โฟลเดอร์ใน
bucket แยกตาม prefix ดังกล่าวตั้งแต่ MVP

## Step 1 — Scaffold + Config Module [DONE — Round 1 PASS, ดู loop-log.md]
ทำ: `go mod init storage-cf`, โครงสร้างโฟลเดอร์ตาม design ใน 01-current-state.md,
Config Module อ่าน `.env` (alias BUGET/BUCKET), validate โดยไม่ print ค่า,
กำหนด roots เริ่มต้น 2 roots ตามตารางใน 00-goal.md
Check: `go test ./...` ผ่าน; test ว่า key หาย -> error มีแค่ชื่อ key (ไม่มีค่าหลุด);
test ว่า alias ทั้งสองชื่อใช้ได้; test fixture ต้องใช้ค่าปลอม ไม่ใช่ค่าจริงจาก `.env`

## Step 2 — LocalTree Module [DONE — Round 2 PASS มี sub-item symlink unverified บน Windows, ดู loop-log.md]
ทำ: Scan + SHA-256 + exclusion (.env/.git/sys patterns) + include list สำหรับ root config,
path ใช้ `/` ภายในเสมอ
Check: `go test ./...` ผ่านบน temp dir ที่สร้างไฟล์ตัวอย่าง (รวมไฟล์ .env ลองใส่ใน root
แล้วต้องถูกข้าม; root แบบ include list ต้องเห็นเฉพาะไฟล์ใน list);
hash ของไฟล์ที่รู้ค่าแน่นิ่งตรง known vector

## Step 3 — Remote Adapter (R2) + fake [DONE — Round 3 PASS, ดู loop-log.md]
ทำ: Interface List/Get/Put, adapter จริงใช้ S3-compatible client ไปยัง endpoint ของ R2,
adapter fake in-memory สำหรับ test; ใช้ Context7 เช็ก docs ของ library ที่เลือกก่อนเขียน
Check: `go test ./...` ผ่านด้วย fake adapter ครบ List/Get/Put round-trip;
**ยังไม่แตะ bucket จริงในขั้นนี้**

## Step 4 — Sync Engine (Diff/Push/Pull + manifest) [DONE — Round 4 PASS, ดู loop-log.md]
ทำ: manifest.json ต่อ prefix (`Skills/`, `Config/`), object key `objects/<sha256>` ใต้ prefix,
Diff แยก synced/diff/local-only/remote-only, Push อัปโหลดเฉพาะ hash ที่ขาด,
Pull เขียนเฉพาะไฟล์ที่ต่าง/ขาด ไม่ลบไฟล์อื่น
Check: `go test ./...` ผ่าน; integration test ใน temp dir + fake remote:
 push -> ล้าง local -> pull -> ไฟล์กลับครบ hash ตรง; push ซ้ำ -> 0 uploads

## Step 5 — TUI [DONE — Round 5 PASS, ดู loop-log.md]
ทำ: Bubble Tea app เรียก Sync Engine อย่างเดียว: โหลดสถานะแยกตาม root,
แสดงรายการ+filter, ปุ่ม push/pull พร้อมจอยืนยัน diff ก่อน apply,
แสดง progress/error (error ไม่มี secret)
Check: `go test ./...` ผ่าน; รันแอปแบบ headless/smoke: เปิด TUI ได้,
เห็นรายการโฟลเดอร์ทดสอบ, กด `q` ออกได้โดยไม่แก้ไฟล์ใด ๆ

## Step 6 — Cross-compile + Smoke บน R2 จริง [DONE — Round 6 PASS บน TEST prefix, ดู loop-log.md]
เงื่อนไขก่อนเริ่ม: เจ้าของตรวจเนื้อหา `opencode.jsonc`/`AGENTS.md` ด้วยตัวเองแล้วว่า
ไม่มี secret ค้างอยู่ (main/subagent ไม่แสดงเนื้อหาไฟล์ให้ดูใน log)
ทำ: build `windows/amd64` และ `linux/amd64`; ใช้ prefix ทดสอบแยกต่างหาก (เช่น
`test-skills/`, `test-config/` โดย override mapping ชั่วคราว) ใน bucket จริง:
 push โฟลเดอร์ทดสอบเล็ก ๆ -> pull ลงโฟลเดอร์เปล่า -> เทียบ hash -> ลบวัตถุทดสอบทิ้ง
Check: หลักฐานครบตาม Success Criteria ข้อ 2-6 ใน 00-goal.md (คำสั่ง + output ที่ redacted แล้ว)

## Step 7 — ปิดงาน [DONE — Round 7 close-out ใน loop-log.md + plan/usage.md]
ทำ: สรุปวิธีใช้สั้น ๆ ให้เจ้าของ (ตำแหน่งไฟล์ .env, คำสั่ง build/run บน Windows+Linux,
ข้อจำกัด last-push-wins และว่า MVP ไม่ลบไฟล์)
Check: ทุก Success Criteria มี evidence ใน loop-log.md; ถ้าไม่ครบห้ามปิดงาน
