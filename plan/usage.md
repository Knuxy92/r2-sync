# วิธีใช้ storage-cf (MVP)

TUI ซิงก์โฟลเดอร์ตั้งค่าขึ้น/ลง Cloudflare R2: Push = เครื่องนี้ขึ้น bucket, Pull = bucket ลงเครื่องนี้

## Build / Run
- Windows: `go build -o storage-cf.exe ./cmd/storage-cf` แล้วรันจากโฟลเดอร์ที่มี `.env`
- Linux: `GOOS=linux GOARCH=amd64 go build -o storage-cf ./cmd/storage-cf`
- ระหว่างพัฒนา: `go run ./cmd/storage-cf` จากโฟลเดอร์ Storage-cf (อ่าน .env ใน cwd, ถ้าไม่มีดูข้าง exe)
- .env ต้องมี: R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUGET_NAME (หรือ R2_BUCKET_NAME), ACCOUNT_ID — ห้าม commit/push ไฟล์นี้ (อยู่ใน .gitignore แล้ว)
- เปิดครั้งแรกโดยไม่มี .env และไม่มีค่าใน env: โปรแกรมจะบอกว่าขาด key ไหน แล้วถามใส่ทีละตัวในเทอร์มินัล จากนั้นเขียนไฟล์ `.env` ให้เอง (ค่าที่ขาดเท่านั้น secret พิมพ์แล้วไม่โชว์) — ถ้า stdin ไม่ใช่เทอร์มินัลจะบอกวิธีสร้างไฟล์แทน

## Roots (prefix ใน bucket)
- `Skills/` <- `~/.agents/skills` (ทั้งโฟลเดอร์)
- `Config/` <- `~/.config/opencode` เฉพาะ `AGENTS.md` + `opencode.jsonc` เท่านั้น
- `.env` และ `.git` ถูกข้ามเสมอทุกโฟลเดอร์

## Keys ใน TUI
- `tab` สลับ root, `j/k` หรือลูกศรเลื่อน, `r` refresh
- `p` Push / `P` Pull -> หน้าจอ confirm แสดงรายการก่อน กด `y` ทำจริง `n`/`esc` ยกเลิก
- `q` ออก | สถานะ: synced / differs / local-only / remote-only, `MISSING-OBJ` = manifest ชี้ object ที่หาย

## ข้อจำกัด MVP (รู้ก่อนใช้)
- ไม่ลบไฟล์ฝั่งไหนเลย: Push/Pull เขียนทับเฉพาะไฟล์ที่ differs และไฟล์ใหม่เท่านั้น (last-push-wins เมื่อกดยืนยัน)
- ไม่มีเข้ารหัส, ไม่มี auto-sync/watch, สร้าง bucket ให้ไม่ได้, ไม่รวม git
- ไฟล์ synced ที่ object หายใน remote จะไม่ถูกซ่อมอัตโนมัติ (ดู marker MISSING-OBJ ใน TUI)

## รัน smoke กับ R2 จริงซ้ำ (TEST prefix)
`go run ./cmd/r2smoke` จาก Storage-cf/ — push/pull ใต้ TestSmoke/<เวลา>/ แล้วลบวัตถุทดสอบทิ้งเองทุกครั้ง

## หมายเหตุประสิทธิภาพ
- Push/Pull จากหน้าจอส่งไฟล์พร้อมกัน 8 ไฟล์ (เร็วกว่าแบบทีละไฟล์มากเวลาไฟล์เยอะ)
  กด esc หยุดกลางคันได้เหมือนเดิม ไฟล์ที่ส่งไม่เสร็จจะไม่ถูกบันทึกใน manifest ว่าซิงค์แล้ว
  Push ซ้ำจะข้ามไฟล์ที่ขึ้นไปแล้วและส่งเฉพาะที่เหลือต่อ
