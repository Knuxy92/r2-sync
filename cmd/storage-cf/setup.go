package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"storage-cf/internal/config"
)

var setupKeys = []string{
	config.KeyAccessKeyID,
	config.KeySecretAccessKey,
	config.KeyBucketName,
	config.KeyAccountID,
}

func stdinIsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func configValues(cfg *config.Config) map[string]string {
	values := make(map[string]string, len(setupKeys))
	if cfg == nil {
		return values
	}
	for _, key := range setupKeys {
		switch key {
		case config.KeyAccessKeyID:
			values[key] = cfg.AccessKeyID
		case config.KeySecretAccessKey:
			values[key] = cfg.SecretAccessKey
		case config.KeyBucketName:
			values[key] = cfg.BucketName
		case config.KeyAccountID:
			values[key] = cfg.AccountID
		}
	}
	return values
}

// runGuidedSetup handles missing config keys on first run. It prompts only
// for keys listed in missing, merges answers with existing values, and
// writes them to destPath. Entered values are never printed back; the
// secret is read without echo when in is the real stdin terminal.
func runGuidedSetup(in io.Reader, out io.Writer, destPath string, isTerminal bool, missing []string, existing map[string]string) error {
	wanted := make(map[string]bool, len(missing))
	for _, key := range missing {
		wanted[key] = true
	}
	var todo []string
	for _, key := range setupKeys {
		if wanted[key] {
			todo = append(todo, key)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	merged := make(map[string]string, len(setupKeys))
	for _, key := range setupKeys {
		if v := existing[key]; v != "" {
			merged[key] = v
		}
	}

	if !isTerminal {
		fmt.Fprintf(out, "โปรแกรมยังตั้งค่า R2 ไม่ครบ: ขาด %s\n", strings.Join(todo, ", "))
		fmt.Fprintf(out, "สร้างไฟล์ .env (โปรแกรมจะอ่านจากไฟล์ .env ในโฟลเดอร์ปัจจุบัน หรือข้างไฟล์โปรแกรม) แล้วใส่ค่าตามตัวอย่าง:\n")
		for _, key := range setupKeys {
			fmt.Fprintf(out, "%s=\n", key)
		}
		return fmt.Errorf("missing required config keys: %s", strings.Join(todo, ", "))
	}

	fmt.Fprintf(out, "โปรแกรมยังตั้งค่า R2 ไม่ครบ: ขาด %s\nกรอกค่าทีละข้อ:\n", strings.Join(todo, ", "))
	for _, key := range todo {
		fmt.Fprintf(out, "%s: ", key)
		value, err := readSetupValue(in, out, key, isTerminal)
		if err != nil {
			return err
		}
		if value == "" {
			return fmt.Errorf("no value provided for %s; run the program again", key)
		}
		merged[key] = value
	}
	if err := config.WriteEnvFile(destPath, merged); err != nil {
		return err
	}
	fmt.Fprintf(out, "เขียนไฟล์ %s ในโฟลเดอร์ปัจจุบันแล้ว\n", destPath)
	return nil
}

func readSetupValue(in io.Reader, out io.Writer, key string, isTerminal bool) (string, error) {
	if key == config.KeySecretAccessKey && isTerminal {
		if f, ok := in.(*os.File); ok {
			raw, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(out)
			if err != nil {
				return "", fmt.Errorf("no value provided for %s: %w", key, err)
			}
			return strings.TrimSpace(string(raw)), nil
		}
	}
	line, err := readSetupLine(in)
	value := strings.TrimSpace(line)
	if err != nil {
		if value != "" && err == io.EOF {
			return value, nil
		}
		if err == io.EOF {
			return "", fmt.Errorf("no value provided for %s: %w", key, io.EOF)
		}
		return "", fmt.Errorf("read value for %s: %w", key, err)
	}
	return value, nil
}

// readSetupLine reads one line byte by byte (no buffered over-read, so the
// password prompt can safely bypass it on the real terminal).
func readSetupLine(r io.Reader) (string, error) {
	var b strings.Builder
	var one [1]byte
	for {
		n, err := r.Read(one[:])
		if n > 0 {
			if one[0] == '\n' {
				return b.String(), nil
			}
			b.WriteByte(one[0])
		}
		if err != nil {
			return b.String(), err
		}
		if n == 0 {
			return b.String(), io.EOF
		}
	}
}
