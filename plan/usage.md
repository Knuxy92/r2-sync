# วิธีใช้ r2-sync (MVP)

TUI ซิงก์โฟลเดอร์ตั้งค่าขึ้น/ลง Cloudflare R2: Push = เครื่องนี้ขึ้น bucket, Pull = bucket ลงเครื่องนี้

## Build / Run
- Windows: `go build -o r2-sync.exe ./cmd/r2-sync` แล้วรันจากโฟลเดอร์ที่มี `.env`
- Linux: `GOOS=linux GOARCH=amd64 go build -o r2-sync ./cmd/r2-sync`
- ระหว่างพัฒนา: `go run ./cmd/r2-sync` จากโฟลเดอร์ r2-sync (อ่าน .env ใน cwd, ถ้าไม่มีดูข้าง exe)
- .env ต้องมี: R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUGET_NAME (หรือ R2_BUCKET_NAME), ACCOUNT_ID — ห้าม commit/push ไฟล์นี้ (อยู่ใน .gitignore แล้ว)
- คำแนะนำ token: สร้าง R2 API token แบบจำกัดเฉพาะ bucket ที่ใช้ สิทธิ์ Object Read & Write แทน admin token ทั้งบัญชี (แอปใช้ List/Get/Put/Presign/Delete)
- .env: inline comment หลังค่าต้องเว้นวรรคหน้า # เช่น `KEY=value # comment` ส่วน comment จะถูกตัดทิ้ง ส่วน # ที่อยู่ใน quotes ไม่ถูกตัด และค่าที่ครอบด้วย quotes ทั้งค่าเก็บเนื้อข้างในตามเดิม (ตัดเฉพาะเครื่องหมาย quotes ออก) env ที่ตั้งเป็นช่องว่างล้วนไม่ชนะค่าในไฟล์ ค่าใน .env ยังมีผล
- `config.yaml` พัง: แอปเปิดต่อแบบ degraded ด้วย roots builtins และโชว์ warning บน Home ไม่ exit ส่วน custom roots/share policy จากไฟล์ที่พังจะไม่ถูกใช้
- Audit log: ไฟล์ `r2-sync-audit.log` อยู่ข้างไฟล์ `.env` หนึ่งบรรทัดต่อ Push/Pull/Share/Revoke/Save เก็บเวลา op target/key และผลเท่านั้น ไม่มี URL เต็มหรือ secret เขียน log ไม่ได้จะไม่ทำให้งานหลักพัง
- เปิดครั้งแรกโดยไม่มี .env และไม่มีค่าใน env (ต้องรันในเทอร์มินัล): โปรแกรมเข้า TUI หน้า Home พร้อมแบนเนอร์อังกฤษ `▲ R2 not configured — missing: ... — press s to set up` แถว root ทั้งหมดกดเข้าไม่ได้ กด `s` หรือ `Enter` เปิดฟอร์ม `R2 Setup`: `tab`/`↑`/`↓` เลือกช่อง, `Enter` บันทึก, `Esc` ยกเลิกกลับ Home ไม่เขียนไฟล์, `Ctrl+C` ออก — ค่าที่มีอยู่แล้วถูกเติมไว้ให้ยกเว้น secret (ว่างเสมอ แสดงเป็น • ขณะพิมพ์) วางค่าด้วย Ctrl+V ได้บนเทอร์มินัลที่รองรับ bracketed paste (Windows Terminal ให้ Ctrl+V, iTerm2 ให้ Cmd+V) — ข้อความที่วางถูกตัด CR/LF และตัวอักษรควบคุมออกเป็นบรรทัดเดียวและไม่กดบันทึกเอง; บนเทอร์มินัลที่ไม่รองรับข้อความจะมาทีละตัวอักษรเหมือนพิมพ์เอง
- โยนไฟล์/โฟลเดอร์เข้า terminal (drag-drop หรือวาง path ด้วย Ctrl+V) ขณะอยู่หน้า Home หรือหน้า List (ไม่ใช่ตอนพิมพ์ค้นหา และไม่ใช่ในช่อง setup): เปิดหน้ายืนยัน Share ทันที path แรกคือไฟล์ที่จะแชร์ ถ้าวางมาหลาย path ใช้เฉพาะ path แรก เลือกอายุได้ `1h 3h 5h 1d 3d 7d` (default `1d`) ด้วย `tab`/`↑`/`↓` หรือเลข `1`-`6` กด `Enter` เริ่มแชร์ ไฟล์ที่ถูกตัดตาม share policy จะแสดงในรายการ Skipped หลังเสร็จ ได้ลิงก์พร้อมวันหมดอายุในหน้า result (ชื่อไฟล์เป็นลิงก์ กด Ctrl+Click เปิดในเบราว์เซอร์บนเทอร์มินัลที่รองรับ hyperlink กด `c` หรือคลิกปุ่มซ้ายที่ใดก็ได้บนบรรทัด Link (ทั้งบรรทัด เฉพาะหน้า result) เพื่อ copy ลิงก์เต็มลง clipboard — ระบบจะเรียก tool clipboard ของ OS ก่อน (Linux: `wl-copy` ถ้ามี Wayland, `xclip -selection clipboard -in`, `xsel --clipboard --input`; macOS `pbcopy`; Windows `clip`) แล้วรอผลจริง; สำเร็จจะขึ้น “✓ Copied — paste it anywhere” + `Link copied`; ถ้าไม่มี tool หรือเรียกไม่สำเร็จจะ fallback เป็น OSC 52 ของ terminal พร้อมข้อความ “✓ Copy sent to terminal” และคำเตือน `Terminal clipboard fallback (OSC 52) — paste may be empty` + วิธีติดตั้ง `wl-clipboard`/`xclip`/`xsel` (ไม่หลอกว่าวางได้แน่) — ระหว่างคัดลอกขึ้น `(copying…)`) กด `d` เพิกถอนลิงก์ (ลบ object ทิ้ง) `esc` กลับหน้าก่อน ระหว่างแชร์ `esc` ยกเลิกกลับหน้ายืนยัน
- ถ้า config ขาดแต่ stdin ไม่ใช่เทอร์มินัล: โปรแกรมพิมพ์คำแนะนำภาษาอังกฤษลง stderr (ชื่อ key ที่ขาด + ตัวอย่าง 4 บรรทัด `KEY=` + บอกให้รันในเทอร์มินัลหรือตั้ง env) แล้ว exit 1 โดยไม่เขียนไฟล์และไม่พิมพ์ค่าที่ตั้งไว้กลับออกไป

| สถานการณ์ | ผู้ใช้เห็นอะไร | ระบบทำอะไร |
| --- | --- | --- |
| ขาด .env/key บน tty | Home โชว์แบนเนอร์ R2 not configured + ชื่อ key ที่ขาด, ทุก root เป็น unavailable กด `s`/`Enter` เปิดฟอร์ม R2 Setup | เข้า TUI ด้วย remote ว่าง ไม่ probe และไม่เข้า root; ยังไม่เขียนไฟล์จนกว่าจะกดบันทึกในฟอร์ม |
| ขาด key แบบ non-tty | stderr เป็นคำแนะนำอังกฤษบอก key ที่ขาดและตัวอย่าง `KEY=` 4 บรรทัด แล้ว exit 1 | ไม่เขียนไฟล์ ไม่พิมพ์ค่า config ที่มีอยู่กลับออกไป |
| ส่งค่าว่างในช่อง Required (ตอนย้ายช่องหรือ Enter) | error อังกฤษรูป `<KEY>: must not be empty` โชว์ในฟอร์มและค้างอยู่ช่องนั้น | ไม่เรียกบันทึกและไม่เขียนไฟล์ |
| access/secret มี space หรือ tab ข้างใน | error `<KEY>: must not contain spaces` | เดิม ไม่บันทึก |
| ACCOUNT_ID ไม่ใช่ 32 ตัวอักษร hex | error `ACCOUNT_ID: must be 32 hex characters` และ focus กระโดดไปช่องนั้น | เดิม ไม่บันทึก |
| bucket สั้น/ยาวผิดช่วง 3-63 หรือมี space/tab/slash/backslash | error `R2_BUCKET_NAME: must be 3-63 characters` หรือ `must not contain spaces or slashes` ตามกรณี | เดิม ไม่บันทึก |
| secret ว่างตอนมีค่าเดิมอยู่แล้ว | บันทึกผ่าน เพราะช่อง secret ไม่บังคับในกรณีนี้ | ค่า secret เดิมถูกคงไว้ใน .env ที่เขียนใหม่ (ค่าที่เว้นว่าง = ใช้ค่าเดิม) |
| secret ว่างตอนไม่มีค่าเดิม | error `R2_SECRET_ACCESS_KEY: must not be empty` | ไม่บันทึก ต้องกรอก secret |
| รูปแบบถูกแต่ key ผิด (probe พัง) | บันทึกสำเร็จแล้ว Home โชว์ `* R2 disconnected` สีแดงพร้อมบรรทัดให้กด `s` แก้ค่า | .env ถูกเขียนและ probe ใหม่ทันทีแต่ไม่ผ่าน; ไม่โชว์ error ดิบ กด `s` เปิดฟอร์มแก้ค่าแล้วบันทึกซ้ำได้ |
| .env อ่าน/parse พัง | stderr error แล้ว exit 1 ก่อนเข้า TUI | ไม่เปิดฟอร์ม setup มากลืน error นี้ |
| env จริงทับไฟล์ | ค่าที่อยู่ใน env (ไม่ว่าง) ชนะค่าในไฟล์ทั้งตอนเปิดและตอนโหลดซ้ำหลังบันทึก | ตอนบันทึกจะเขียนค่า merged (รวมค่าจาก env ที่โหลดมาตอนเปิดและค่าที่กรอกในฟอร์ม) ลง .env; ถ้า env ยังตั้งอยู่ค่าในไฟล์อาจถูก env ทับตอน reload ให้ถอด env ออกแล้วเปิดใหม่หากต้องการให้ค่าจากไฟล์มีผล |
| Esc ระหว่างกรอก / Ctrl+C | Esc กลับ Home ทันทีไม่บันทึก; Esc ระหว่างกำลังบันทึกจะโชว์ `Save cancelled` ในฟอร์มแล้วอยู่ setup ต่อ; Ctrl+C ออกจากโปรแกรม | Esc ไม่เรียกบันทึกและไม่เขียนไฟล์; Esc/Ctrl+C ระหว่างบันทึกยกเลิกการบันทึกนั้น |
| บันทึกสำเร็จ | Home โชว์ `Settings saved to .env` และ probe R2 ใหม่ทันที root เข้าได้เมื่อ probe ผ่าน | รวมค่าเดิมที่เว้นว่างไว้ ตรวจรูปแบบตามลำดับ key มาตรฐาน เขียน .env สิทธิ์ 0600 โหลดใหม่และสลับ remote ให้เป็นค่าชุดใหม่ |

## Roots (prefix ใน bucket)
- `Skills/` <- `~/.agents/skills` (ทั้งโฟลเดอร์)
- `Config/` <- `~/.config/opencode` เฉพาะ `AGENTS.md` + `opencode.jsonc` เท่านั้น
- `.env` และ `.git` ถูกข้ามเสมอทุกโฟลเดอร์

## Keys ใน TUI
- `tab` สลับ root, `j/k` หรือลูกศรเลื่อน, `r` refresh
- `p` Push / `P` Pull -> หน้าจอ confirm แสดงรายการก่อน กด `y` ทำจริง `n`/`esc` ยกเลิก
- ขอบเขต Push คือไฟล์ที่เลือก หรือทุกไฟล์ใต้โฟลเดอร์ปัจจุบันถ้าไม่ได้เลือกไฟล์ ถ้าในขอบเขตมีรายการ remote-only (อยู่ใน manifest ฝั่ง remote แต่หายจากเครื่องนี้) จะเปิดหน้าจอยืนยันลบก่อน แสดงจำนวนกับรายการ path และมีตัวเลือก `[y] delete on remote`, `[n] keep remote`, `[esc] cancel`
- `[y] delete on remote` ทำเครื่องหมายลบแล้วไปหน้า Push confirm ปกติ ซึ่งแสดงจำนวนที่จะลบ กด `Enter` จึงลบ entry ออกจาก manifest และลบ object ที่ไม่มี entry อื่นใน manifest อ้าง SHA เดียวกันบน remote
- `[n] keep remote` ไม่ลบ และไปหน้า Push confirm ต่อถ้ามีไฟล์ต้องอัปโหลด ไม่งั้นขึ้น `nothing to push`
- `[esc] cancel` ยกเลิกโดยไม่มีอะไรเปลี่ยน
- ฝั่ง Pull: ขอบเขตเดียวกับ Push ถ้าในขอบเขตมีรายการ local-only (อยู่เครื่องนี้แต่ไม่มีใน manifest/remote — เช่นถูกลบจากเครื่องอื่นแล้ว หรือเป็นไฟล์ใหม่ที่ยังไม่เคย Push) จะเปิดหน้าจอยืนยันก่อน แสดงจำนวนกับรายการ path สูงสุด 8 + `... and N more` และมีตัวเลือก `[y] delete local`, `[n] keep local`, `[esc] cancel`
- `[y] delete local` ทำเครื่องหมายลบแล้วไปหน้า Pull confirm ปกติ ซึ่งแสดงจำนวน delete; กด `Enter` จึงลบไฟล์ local-only ในขอบเขตนั้นออกจากเครื่อง (ไม่แตะ remote/manifest) และพยายามลบโฟลเดอร์ที่ว่างขึ้นแบบ best-effort; `[n] keep local` ไม่ลบ ไปต่อถ้ามีไฟล์ต้องโหลด ไม่งั้นขึ้น `nothing to pull`; `[esc] cancel` ยกเลิกโดยไม่มีอะไรเปลี่ยน
- ค่าเริ่มต้นคือไม่ลบ: ลบได้เฉพาะเมื่อเลือก `[y]` ในหน้า delete confirm ของ action นั้นแล้วกด `Enter` ในหน้า Push/Pull confirm และลบเฉพาะ remote-only (Push) หรือ local-only (Pull) ในขอบเขตที่เลือก ไฟล์อื่นไม่กระทบ ส่วน object ที่ยังมี entry อื่นใน manifest อ้าง SHA เดียวกันจะถูกเก็บไว้; การลบ object ที่ไม่มี entry อ้างถึง (orphan cleanup) เป็นแบบ best-effort ต่อ SHA
- ข้อความผลลัพธ์ Push แสดง `push done: uploaded X, deleted Y, failed Z` และ Pull แสดง `pull done: downloaded X, deleted Y, failed Z`
- หน้าจอ progress ของ Push/Pull นับรวมรายการที่จะลบ (total = upload/download + delete) และแสดง path ที่กำลังทำทีละรายการ; แถบ progress ใช้บล็อก `░▒▓█` (เขียว=เสร็จ, เหลือง=บางส่วน, เทา=ว่าง) ทั้งหน้า Push/Pull และ Share
- `q` ออก | สถานะ: synced / differs / local-only / remote-only, `MISSING-OBJ` = manifest ชี้ object ที่หาย

## ข้อจำกัด MVP (รู้ก่อนใช้)
- Pull ลบเฉพาะ local-only ในขอบเขตที่เลือกเมื่อเลือก `[y] delete local` แล้วกด `Enter` ในหน้า Pull confirm (ไม่แตะ remote/manifest; local-only อาจเป็นไฟล์ใหม่ที่ยังไม่ Push จึงต้องยืนยันทุกครั้ง); Push เขียนทับเฉพาะไฟล์ที่ differs และไฟล์ใหม่เท่านั้น การลบ remote ทำได้เฉพาะเมื่อเลือก `[y] delete on remote` แล้วกด `Enter` ในหน้า Push confirm และเกิดเฉพาะกับ remote-only ในขอบเขตที่เลือก (last-push-wins เมื่อกดยืนยัน); object ที่ยังมี entry อื่นใน manifest อ้าง SHA เดียวกันจะถูกเก็บไว้; orphan cleanup เป็นแบบ best-effort ต่อ SHA
- ไม่มีเข้ารหัส, ไม่มี auto-sync/watch, สร้าง bucket ให้ไม่ได้, ไม่รวม git
- ไฟล์บน R2 เป็น plaintext: ใครเข้าถึง bucket/token ได้อ่านไฟล์ได้โดยตรง
- ลิงก์แชร์เป็นแบบ anyone-with-link: ใครมีลิงก์ก็โหลดไฟล์ได้จนหมดอายุ ไม่ต้องมีบัญชี
- ไฟล์ synced ที่ object หายใน remote จะไม่ถูกซ่อมอัตโนมัติ (ดู marker MISSING-OBJ ใน TUI)

## รัน smoke กับ R2 จริงซ้ำ (TEST prefix)
`go run ./cmd/r2smoke` จาก r2-sync/ — push/pull ใต้ TestSmoke/<เวลา>/ แล้วลบวัตถุทดสอบทิ้งเองทุกครั้ง

## หมายเหตุประสิทธิภาพ
- Push/Pull จากหน้าจอส่งไฟล์พร้อมกัน 8 ไฟล์ (เร็วกว่าแบบทีละไฟล์มากเวลาไฟล์เยอะ)
  กด esc หยุดกลางคันได้เหมือนเดิม ไฟล์ที่ส่งไม่เสร็จจะไม่ถูกบันทึกใน manifest ว่าซิงค์แล้ว
  Push ซ้ำจะข้ามไฟล์ที่ขึ้นไปแล้วและส่งเฉพาะที่เหลือต่อ
