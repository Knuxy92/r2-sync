# 02 — Next Plan

กฎ boss-loop: ครั้งละ 1 step ต่อ subagent 1 คน (session ใหม่ทุก round),
main ตรวจ evidence เองก่อนไปขั้นถัดไป, append log ทุกครั้ง

การตัดสินใจแล้ว (รอบ 0): ภาษา Go; roots = skills (~/.agents/skills -> `Skills/`)
+ config (~/.config/opencode เฉพาะ AGENTS.md, opencode.jsonc -> `Config/`); โฟลเดอร์ใน
bucket แยกตาม prefix ดังกล่าวตั้งแต่ MVP

## Step 1 — Scaffold + Config Module [DONE — Round 1 PASS, ดู loop-log.md]
ทำ: `go mod init r2-sync`, โครงสร้างโฟลเดอร์ตาม design ใน 01-current-state.md,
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

## Step 8 — TUI redesign: เปลือกหน้าจอ (shell-only, mock data) [DONE shell — Round 8 main-verified, รอ Approve จากผู้ใช้]
ทำ: package ใหม่ internal/tuishell + cmd/tui-preview (binary แยก ไม่แทนของเดิม)
หน้าตาตาม mockup ที่ผู้ใช้กำหนด: header + สรุปสถานะ (+ local / ~ differs / - remote / = synced)
พร้อมสี, tree พับได้ ▸/▾ โชว์จำนวน+ขนาดรวมต่อโฟลเดอร์, checkbox [ ]/[x]/[-],
แถวไฟล์มีขนาดขวาสุด, footer 2 บรรทัด (selected count+ขนาด | ตำแหน่ง cursor), ปุ่ม:
tab สลับ root (mock 2 roots), j/k ย้าย, h/l พับ-กาง, space เลือก, a เลือกหมดที่เห็น,
/ search, f วน filter (ค่าเริ่มต้นซ่อน synced), d เปิด diff pane รายไฟล์, r refresh (mock),
p/P เปิด modal ยืนยัน (new/overwrite/delete + ขนาด, enter ยืนยัน, esc ยกเลิก),
หน้k progress ปลอม (แถบ + ไฟล์ปัจจุบัน + failed, esc stop), ? help, q/ctrl+c ออก
สี: +เขียว ~เหลือง -ฟ้า =เทา แดงเฉพาะ error/overwrite (lipgloss v2 ถ้าใช้ได้ ไม่ชน dep เดิม จะเช็คก่อน)
Check: go test ./... ผ่าน (เทสต์ขับ Update ด้วย mock), build win+linux ของ cmd/tui-preview,
กดดูจริงได้ด้วย go run ./cmd/tui-preview — ห้ามต่อ engine/R2/ไฟล์จริงในขั้นนี้เด็ดขาด
Gate: ผู้ใช้เห็นหน้าจอจริงแล้ว Approve/แก้ทรงก่อนเริ่ม Step 9 — main ห้ามสั่ง wiring ก่อน Approve

## Step 8b — หน้า Home/Welcome + Custom (shell ปลอม) [DONE shell — Round 9 main-verified, รอ Approve ภาพ]
ทำ: เพิ่มหน้าจอแรกใน internal/tuishell ก่อนหน้ารายการ:
- หัวข้อ Welcome Back! เป็นตัวอักษรบล็อก 3D (ตัวอักษรใหญ่แบบมีเงา ใช้ █ ไล่เฉด)
  จอแคบให้ถอยเป็นตัวใหญ่ธรรมดา ห้ามล้นจอพัง
- บรรทัดสถานะเชื่อมต่อ: จุดสี + ข้อความ (รอบนี้ mock เขียว "connected" โครงโค้ดรองรับสถานะจริงรอบ Step 9)
- เมนู [ Skills ] [ Config ] [ โฟลเดอร์ Custom... ] เลื่อนด้วย j/k, enter เข้าหน้ารายการเดิม,
  esc ในหน้ารายการกลับ Home, q/ctrl+c ออกทุกหน้า
- Custom ปลอมโชว์ครบอาการ: อันปกติ (pullPath ว่าง -> ใช้ ~/Title + warning สีเหลืองใต้เมนู),
  อัน PathTarget ว่าง -> ปุ่มเทา enter ไม่ได้ + เหตุผลใต้เมนู
Check: เทสต์ขับ Update: เปิดมาเห็น Home, enter เข้า Skills, esc กลับ, อันเทาเข้าไม่ได้,
build preview win+linux — ยังห้ามอ่าน config.yaml จริง/ต่อ R2 ในขั้นนี้

## Step 9 — TUI redesign: ของจริง + Home สถานะจริง + config.yaml [DONE — Round 11,12,13a,13a-fix,13b ผ่าน main-verified, ดู loop-log.md]
แยกทำ 3 รอบย่อย (Round 11/12/13) ห้ามรวมรอบเดียว:
- 9a engine: ProgressEvent ต่อไฟล์ + callback, PushWithProgress/PullWithProgress แบบ
  continue-on-error (ไฟล์ fail ไม่ลง manifest ว่าตรงกัน: local-only ที่ fail ไม่ใส่ manifest,
  differs ที่ fail เก็บ hash เดิมของ remote), ctx cancel = หยุดกลางคันไม่เขียน manifest,
  Push/Pull เดิมคงพฤติกรรม abort-on-error เป๊ะ (wrapper) ไม่ให้ smoke เก่าพัง
- 9b config.yaml: โหลดไฟล์ config.yaml (cwd -> ข้าง exe แบบ .env) โครง custom[{title,des,
  config{pathTarget,pullPath}}], validate -> warnings/disabled ตามกฎ Round 8 addendum,
  Root เพิ่ม PullLocalPath (ว่าง=LocalPath เดิม) และ engine Pull ใช้ปลายทางนั้น,
  prefix ของ Custom = <Title>/, ขยาย ~ เป็น home dir จริง
- 9c wiring: tuishell เลิก mock (สร้าง tree จาก Plan จริง, selection อ้าง path),
  Home สถานะ R2 จาก probe จริง + ชื่อผู้ใช้จาก OS + last sync จากเวลาแก้ manifest ฝั่ง R2,
  cmd/r2-sync ใช้ tuishell แทน internal/tui เดิม (ลบของเดิมหลังเทสต์ wiring ผ่าน),
  cmd/tui-preview ถอดหรือชี้ไปตัวจริงตามความเหมาะสมที่ main เคาะรอบนั้น
  แยก 9c เป็น 13a/13b: 13a = Backend seam + ข้อมูล Plan จริง + progress/esc/subset + main สลับไป tuishell
  (+ MockBackend ให้ preview/เทสต์ใช้ต่อ, ลบ internal/tui เดิม); 13b = Home probe สถานะ R2 จริง
  (timeout, ไม่โชว์ error ดิบ) + last sync จาก manifest LastModified (remote.Object เพิ่ม UpdatedAt)

ทำ: ต่อ tuishell เข้ากับข้อมูลจริงจาก Plan (สร้าง tree จาก entries, รวมจำนวน/ขนาดต่อโฟลเดอร์),
engine เพิ่ม progress events ต่อไฟล์ + ctx cancel จาก esc + continue-on-error
(ไฟล์ที่ fail ต้องไม่ถูกเขียนลง manifest ว่าตรงกัน: differs ที่ fail เก็บ hash เดิมของ remote,
local-only ที่ fail ไม่ใส่ใน manifest), p/P ใช้ selection หรือ cursor row ตาม spec,
modal แสดงตัวเลขจริง, progress bar ตัวเลขจริง, แทน internal/tui เดิมใน cmd/r2-sync
Check: go vet/test ผ่าน; เทสต์ Fake: push บางส่วนกด esc หยุด -> manifest ถูกต้องตามไฟล์ที่สำเร็จ,
ไฟล์ fail ยัง local-only/differs ใน diff รอบถัดไป; smoke R2 จริงเฉพาะ TEST prefix เหมือนเดิม

## Step 11 — Share Service: แชร์ไฟล์/โฟลเดอร์ด้วยลิงก์หมดอายุ 1h–7d ผ่าน drag-drop [อนุมัติแล้ว — ค่าเริ่มต้นตามแผนทุกข้อ]
Goal: โยนไฟล์/โฟลเดอร์เข้า terminal -> อัปขึ้น R2 ใต้ Share/<id>/ -> ได้ presigned URL หมดอายุตามขั้นบันไดที่เลือก (1h 3h 5h 1d 3d 7d) โดยโฟลเดอร์ที่แชร์ตัดไฟล์ต้องห้ามตามกฎใน config.yaml อัตโนมัติ
Scope: In = โมดูล internal/share ใหม่ (เดินไฟล์+นโยบาย exclude+zip โฟลเดอร์+อัป+presign), seam Presigner/Deleter แบบ optional ใน internal/remote, ส่วน share.exclude ใน config.yaml (รายกฎเปิด/ปิดได้ ค่าเริ่มต้นเปิดทุกกฎ), tuishell รับ drop/paste path + หน้าเลือกเวลา/ยืนยัน/progress/ผลลิงก์, backend.Share, usage.md
Scope: Out = พฤติกรรม Push/Pull/Diff เดิม, หน้าเว็บ share page, auto-cleanup object หมดอายุในรอบแรก (object ค้างจนลบเองหรือตั้ง lifecycle rule ที่ R2 dashboard), แตะ R2 จริงจนกว่าจะ approve ขั้น smoke แยก
Findings:
- Remote seam มีแค่ List/Get/Put (internal/remote/remote.go) — ไม่มี presign/delete ต้องเติมแบบ optional interface เพื่อไม่พัง adapter เดิม
- Bubble Tea v2.4.1 เปิด bracketed paste อยู่แล้ว การโยนไฟล์ใส่ terminal จึงมาเป็น PasteMsg ข้อความ path ได้เลย แต่ updatePaste (tuishell.go:1155) ปัจจุบันรับเฉพาะ setup/search และ sanitize ตัด newline ทิ้ง — path หลายบรรทัดต้อง parse จากข้อความดิบแยกอีกทาง
- customcfg.File (internal/customcfg/customcfg.go) มีแค่ Custom เติม field Share ได้ โหลด config.yaml ไฟล์เดียวกับ .env (cwd -> ข้าง exe)
- localtree ตัด .env/.git แบบ hard-code (localtree.go:54,59,90) ใช้ตรง ๆ ไม่ได้เพราะ share ต้องการ toggle รายกฎ + เดิน path อิสระนอก root -> walker ใหม่ใน share
- minio PresignedGetObject ใช้กับ R2 ได้ตามมาตรฐาน S3 และเพดาน presign คือ 7 วันเป๊ะ ตรงขั้นบันไดสูงสุดที่ขอ — ยัง unverified บน R2 จริงจนถึงขั้น smoke; archive/zip เป็น stdlib ไม่ต้องเพิ่ม dep
Approach:
- Presigned URL ไม่ใช่ public bucket: ลิงก์หมดอายุเอง ไม่ต้องเปิด bucket เป็น public. ทางเลือกที่แพ้: public URL (เปิดทั้ง bucket ไม่หมดอายุ), อัปแยกไฟล์ในโฟลเดอร์แล้วแจกหลาย URL (รกผู้รับ)
- โฟลเดอร์ zip ก้อนเดียวก่อนอัป (stream ลง temp file + ลบ temp ทิ้งหลังอัป) ได้ URL เดียว ไฟล์เดี่ยวอัปตรง ๆ ใต้ Share/<random12hex>/ เช่นกัน
Steps:
1. Round 19a internal/remote: optional Presigner{PresignGet(ctx,key,expiry)} + Deleter{Delete(ctx,key)}; R2 ใช้ PresignedGetObject/RemoveObject, Fake คืน URL ปลอม deterministic + ลบจริง — Check: เทสต์ remote ผ่าน, ไม่มี network ในเทสต์
2. Round 19b internal/share: รับ paths -> Stat แยกไฟล์/โฟลเดอร์ -> เดินตามนโยบาย -> zip โฟลเดอร์ลง temp -> อัป Share/<id>/ + progress callback รายไฟล์ -> ผล {ID, Items, SkippedSummary} — Check: เทสต์ temp dirs (ไฟล์เดี่ยว, โฟลเดอร์ซ้อน, ทุกกฎ exclude, zip อ่านกลับเนื้อหาตรง)
3. Round 19c config.yaml share.exclude: ResolveShare คืน policy ค่าเริ่มต้นเปิดทุกกฎ เสนอกฎ: envFiles(ล็อก), secretKeys .pem/.key(ล็อก), vcs(.git/.svn/.hg), nodeModules, buildOutputs(dist/build/out/target/.next/.cache), pythonCache(__pycache__/venv/.venv), osJunk(.DS_Store/Thumbs.db/desktop.ini), logsTemp(*.log/*.tmp) — Check: เทสต์ customcfg (ไม่มี section = เปิดทุกกฎ, ปิดรายกฎมีผลเฉพาะกฎนั้น)
4. Round 20 tuishell+backend: PasteMsg นอกช่องกรอก = drop paths (parse ดิบ: แยกบรรทัด, ตัด quote, unescape, ใช้เฉพาะ path ที่มีจริง) -> หน้า confirm (รายการ+ขนาดรวม+สรุปถูกตัดตามกฎ+picker เวลา tab/ลูกศร/เลข 1-6 ค่าเริ่มต้น 1d) -> progress -> หน้าผล URL+หมดอายุ+เตือนใครมีลิงก์โหลดได้ (กด d ลบทิ้ง revoke) — Check: เทสต์ synthetic paste, esc ไม่เรียกอัป, .env ในโฟลเดอร์ที่ drop ไม่หลุดไป Fake
5. Round 21 usage.md + smoke R2 จริง (approve แยกก่อนรัน): แชร์ dummy ขึ้น ShareTest/<id>/ โหลด URL กลับ hash ตรง แล้วลบเกลี้ยง — Check: หลักฐานรันจริง + cleanup เหลือ 0
Risks: รูปแบบ path จาก drag-drop ต่างตาม terminal/OS (quote/escape) -> parser ระวัง + ใช้ path ที่มีจริงเท่านั้นแล้วบอกจำนวนที่ทิ้ง; presign บน R2 อาจคลาดจาก S3 -> smoke จริงก่อนใช้ fail แล้วลบ object ทิ้งไม่ค้าง; โฟลเดอร์ใหญ่ zip กิน disk temp -> stream ไม่ถือ memory; URL หลุดใครก็โหลดได้จนหมดเวลา -> เตือนบนหน้าผล + default 1d + revoke ด้วย d
Success: โยนไฟล์เดี่ยวเข้า terminal ได้ URL โหลดกลับเนื้อหาตรง; โฟลเดอร์ปน node_modules/dist/.env แชร์แล้วไม่มีไฟล์เหล่านั้นใน zip; ปิดกฎใน yaml แล้วไฟล์กฎนั้นกลับมาแชร์ได้ (ยกเว้นกฎล็อก); เลือก 7d ได้ไม่เกินเพดาน esc ยกเลิกไม่มี object ขึ้น; เทสต์ทุก package ผ่าน + smoke R2 จริง 1 ครั้งปลายทาง
Assumptions/Open (รอเคาะ): 1) โฟลเดอร์แบบ zip ก้อนเดียว (แนะนำ) หรือลิงก์รายไฟล์? 2) default เวลา = 1d โอเคไหม? 3) .env/.pem/.key ล็อกตัดห้ามปิดใน yaml (แนะนำ) หรือปิดได้หมด? 4) เปิด share ด้วย drag-drop อย่างเดียวพอรอบแรก หรือต้องมีปุ่มพิมพ์ path เองด้วย? 5) object หลังหมดอายุค้างใน bucket ก่อนรอบแรกยอมรับไหม?
## Round 28 — แจ้ง/ยืนยันลบไฟล์ที่หายไปตอน Push [DONE — Round 28 PASS, ดู loop-log.md]
Goal: เมื่อ Push เจอ remote-only (ไฟล์หายจากเครื่องแต่ยังอยู่ฝั่ง remote/manifest) ให้ถามยืนยันว่าลบจริงไหมและจะลบฝั่ง remote ด้วยไหม แล้วจึงลบออกจาก manifest/remote ได้; default = ไม่ลบ
- Engine: Result.Deleted, PushWithProgressSubsetDelete(ctx, plan, only, deletes, onProgress) (wrapper เดิม nil), effective deletes เฉพาะ remote-only, buildManifestFiles ข้าม entry ที่ลบ, ข้าม missing-object fatal สำหรับ entry ที่ลบ, writeManifest ตัด delete path ก่อน merge (กัน resurrect) คืน final entries, หลังเขียน manifest สำเร็จ best-effort ลบ orphan object ผ่าน remote.Deleter เฉพาะ SHA ที่ไม่มี entry ใดอ้างใน final entries, Deleted นับ entry ที่ลบจริง; legacy Push คงเดิม
- Backend: Push(ctx, rootIndex, paths, deletes []string, onProgress) + OpResult.Deleted; อัปเดต Mock/fakeBackend/callers/tests
- TUI: modeDeleteConfirm ถาม y/n/esc พร้อมรายการ; modal แสดงจำนวน delete จริง; ส่ง deletes ตอน startOpCmd; opDone เคลียร์ state; push done แสดง deleted; deletion-only flow ได้; mock flow ปรับ
- Docs/tests: README/usage.md/loop-log; engine/backend/TUI tests ครอบ delete semantics + confirm flows; main verify gofmt/vet/test/build win+linux; commit แยกก้อน + push
Check: gofmt/vet/test/build ผ่าน; remote-only ถูกถามก่อนลบ; n/esc ไม่เปลี่ยนอะไร; y ลบ manifest entry + orphan object; shared SHA ไม่ถูกลบ; cancel ไม่เปลี่ยนอะไร; ไม่แตะ .env/home/R2 จริง

### Round 31 แผน: Pull แจ้ง/ยืนยันลบไฟล์ในเครื่องที่หายไปจาก server (local-only) (รอ Approve)
Goal: เมื่อ manifest/remote ไม่มีไฟล์นี้แล้ว (เช่นเครื่องอื่น Push ยืนยันลบไปแล้ว) แต่เครื่องนี้ยังมีสำเนาอยู่ (Diff เป็น local-only) ตอนกด Pull เดิมจะขึ้น "nothing to pull" เพราะ Pull รับเฉพาะ differs/remote-only — ให้ Pull ถามยืนยันว่าต้องการลบสำเนาในเครื่องทิ้งหรือไม่ แล้วจึงลบได้ (ไม่แตะ remote/manifest)
Scope in: internal/syncengine (delete-aware Pull + progress), cmd/r2-sync/backend.go (Pull รับ deletes), internal/tuishell (generalize หน้า delete confirm ให้ใช้ทั้ง Push และ Pull + modal/progress/result), tests, README.md, plan/usage.md
Scope out: ไม่ลบ/แก้ remote หรือ manifest ตอน Pull (server เป็นฝั่งที่ลบไปแล้ว), ไม่เปลี่ยน Push delete flow เดิม (นอกจาก generalize state/หน้าจอ), legacy sequential Pull/PullWithProgress คงเดิม, ไม่แตะ share/config/CI
Findings:
- Plan สร้างจาก localtree.Scan(root.LocalPath); entry StatusLocalOnly = มีในเครื่อง ไม่มี manifest/remote; Pull เดิม actionable เฉพาะ StatusDiffers/StatusRemoteOnly ทำให้ P เจอ target ว่าง -> "nothing to pull"
- Root อาจมี PullLocalPath (ปลายทาง Pull เขียนผ่าน pullDest) แต่ local-only ที่ผู้ใช้เห็นคือไฟล์ใน root.LocalPath -> การลบฝั่งเครื่องต้องลบที่ root.LocalPath ผ่าน localPath() containment เท่านั้น ไม่ใช่ PullLocalPath
- UI มี modeDeleteConfirm/deleteCandidates/remoteDeletes ของ Push ต้องทำให้รองรับ action: Push = remote-only ลบฝั่ง remote, Pull = local-only ลบฝั่งเครื่อง ใช้ confirm สองชั้นเหมือนกัน (y ที่หน้า delete confirm + Enter ที่ modal)
- ความปลอดภัย: local-only อาจเป็นไฟล์ใหม่ที่ยังไม่เคย Push ก็ได้ -> ต้องถามเสมอ ไม่มี auto-delete, ค่าเริ่มต้นไม่ลบ (n/esc), ลบเฉพาะ local-only ในขอบเขตที่เลือก, ห้ามแตะ synced/differs/remote-only, Pull ต้องไม่เขียน manifest/remote
Steps:
1. Engine (subagent A): เพิ่ม PullWithProgressDelete(ctx, plan, deletes map[string]bool, onProgress) โดย PullWithProgress ส่ง nil deletes และ Pull legacy ไม่เปลี่ยน; effectiveLocalDeletes รับเฉพาะ plan entry StatusLocalOnly ที่อยู่ใน deletes (path อื่น ignore); download action ยังเป็น differs/remote-only ตามเดิม; Total ของ progress = จำนวน downloads + จำนวน effective deletes; หลัง worker ดาวน์โหลดจบและ ctx ยังไม่ cancel ไล่ effective deletes ตามลำดับ: ตรวจ path ด้วย localPath(root.LocalPath, RelPath) -> os.Remove (ถือ os.IsNotExist = สำเร็จ/idempotent) -> สำเร็จบวก Result.Deleted + ส่ง success ProgressEvent (Done สะสม, Total รวม, RelPath) -> ลบโฟลเดอร์ parent ที่ว่างขึ้นไปจนถึงแต่ไม่รวม root แบบ best-effort; ลบพลาดบันทึก Failed/FailedPaths แล้วทำต่อ; ctx cancel ระหว่างทางหยุดก่อนลบที่เหลือ; ไม่เขียน manifest/remote
   Check: local-only ถูกลบจริงเฉพาะที่อยู่ใน deletes; synced/differs/remote-only ไม่อยู่ใน delete set ไม่ถูกแตะ; path นอก root/traversal reject; ไฟล์หายอยู่แล้วไม่ error; combined download+delete ได้ Total/Done ต่อเนื่อง; cancel ไม่ลบที่เหลือ; ลบพลาดไม่ abort; PullLocalPath ถูกต้องลบที่ LocalPath; Pull legacy/PullWithProgress เดิมไม่ลบ
2. Backend (subagent A): เปลี่ยน Backend.Pull(ctx, rootIndex, paths, deletes []string, onProgress) -> subset plan รวม path ที่ขอ + path local-only ที่จะลบ, trim deletes, เรียก PullWithProgressDelete, map OpResult.Deleted; guards/audit เดิม; อัปเดต MockBackend/fakeBackend/callers/tests ทั้งหมด
   Check: backend ส่ง deletes ถึง engine และคืน Deleted/Failed ถูก; deletes ที่ไม่ใช่ local-only ไม่ทำให้ Pull ดาวน์โหลดเกิน path; audit ไม่เปลี่ยน
3. TUI (subagent B): generalize หน้า delete confirm ตาม action (state confirmedDeletes ใช้ร่วมกัน):
   - collectDeleteCandidates(action): scope เดียวกับ collectTargets (selected files ถ้ามี ไม่งั้น descendants ของ node ปัจจุบัน) — Push กรอง StatusRemoteOnly, Pull กรอง StatusLocalOnly
   - กด P: targets=collectTargets(pull), deleteCandidates=collectDeleteCandidates(pull), confirmed=nil; ถ้าว่างทั้งคู่ -> "nothing to pull"; ถ้ามี deleteCandidates -> modeDeleteConfirm (แม้ targets ว่าง); ไม่งั้น modeModal
   - หน้า Pull delete confirm: copy ต่างจาก Push — title "Missing on remote — delete local copy too?", count "N file(s) on this machine but not on remote", list สูงสุด 8 + "... and N more" แบบเดิม (stripTerminalControl + truncate), footer "[y] delete local   [n] keep local   [esc] cancel"; สี/กรอบแบบเดียวกับ Push; y -> เก็บ path ลง confirmedDeletes แล้ว modeModal; n -> keep (ถ้า targets ว่าง -> modeList "nothing to pull" ไม่งั้น modeModal); esc -> ยกเลิกทั้งหมดไม่เปลี่ยนอะไร
   - modal แสดงจำนวน delete ของ Pull ด้วย (body label "delete local"/"delete remote" โดย Push ยังมีข้อความ "%d delete"); Enter -> progressState.total = len(targets)+len(confirmedDeletes), mock tick นับ delete ช่องท้าย done++ เหมือนเดิม, startOpCmd ส่ง deletes ให้ Pull/Push; opDone/cancel/result เคลียร์ state ครบ
   - ผล Pull: "pull done: downloaded %d, deleted %d, failed %d" (mock/cancel ปรับตามสมควร); deletion-only pull (targets ว่าง) ไปหน้า progress/result ได้จริง
   - Tests: อัปเดตเทสต์ Push เดิมที่ถูก generalize; เพิ่มเคส P มี local-only เปิด confirm copy Pull, y ส่ง deletes ถึง backend, n keep, esc cancel, scope selection, sanitize ชื่อไฟล์มี escape, combined Pull+delete, delete-only flow, modal แสดงจำนวน delete
4. Docs + main verify: README.md + plan/usage.md อธิบาย Pull จะถามลบสำเนาในเครื่องเมื่อเจอไฟล์ที่ server ไม่มีแล้ว (local-only อาจเป็นไฟล์ใหม่ที่ยังไม่ push ด้วย จึงต้องยืนยัน), append ผล Round 31 ลง plan/loop-log.md + อัปเดต plan/02-next-plan.md (append-only), gofmt -l . ว่าง, go vet ./... = 0, go test -count=1 ./... ผ่านทุก package + -count=3 แพ็กเกจที่แก้, build windows/linux ผ่าน, git diff --check; commit แยกก้อน feat(sync)/feat(tui)/docs(plan) + push ตาม workflow repo หลัง Approve
Risks/rollback: เผลอลบไฟล์ใหม่ที่ยังไม่ Push -> mitigate ด้วยการถามเสมอ default keep, จำกัด scope, engine เช็ค StatusLocalOnly ซ้ำ, confirm สองชั้น, เทสต์ครอบ; partial deletion ถ้า error กลางทางไฟล์ที่ลบแล้วกลับคืนไม่ได้ (แสดง FailedPaths); rollback = revert commit (ไม่มี migration); Pull ไม่แตะ remote จึงย้อนกลับได้โดย Pull ใหม่จาก server ถ้ายังมี object
Success criteria: กด P บนเครื่องที่มีแต่ local-only เปิดหน้าถามลบฝั่งเครื่องได้, y+Enter ลบเฉพาะ local-only ใน scope และแสดงผล deleted ถูก, n/esc ไม่ลบอะไร, flow Push เดิมไม่ regress, เทสต์/build ผ่าน
ต้องไม่แตะ: .env จริง, home จริง, R2 จริง, remote/manifest ใน Pull, Push delete safety เดิม, validate manifest/tee-verify/cancel rules เดิม
Plan status: รอผู้ใช้ Approve ก่อน dispatch
Plan status: DONE/PASS (main-verified Round 31) — ดูผลละเอียดใน loop-log.md

## Round 32 — Click-to-copy Linux fix (native clipboard + OSC52 fallback + wider click hit area)
Plan status: DONE/PASS (main-verified Round 32) — รายละเอียด/ผลใน plan/loop-log.md (Round 32)
