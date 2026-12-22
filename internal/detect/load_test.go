package detect

import "testing"

func check(t *testing.T, in string, powershell bool, want string) {
	t.Helper()
	if got, why := CheckLoad(in, powershell); string(got) != want || (why == "") != (want == "") {
		t.Errorf("%s: got %q (%s), want %q", in, got, why, want)
	}
}

// These commands are text for the parser. None of them is ever run.
func TestCheckLoad(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"stress-ng --cpu 8", "load"},
		{"ssh box stress-ng --cpu 8", ""},
		{`ssh box "stress-ng --cpu 8; uptime"`, ""},
		{`rg "stress-ng"`, ""},
		{`git commit -m "ban stress-ng && k6 run x"`, ""},
		{"git commit -F - <<'EOF'\nstress-ng --cpu 8\nEOF\n", ""},
		{"# stress-ng --cpu 8\nls", ""},
		{"npm test", ""},
		{"go test ./...", ""},
		{"go test -bench . -cpu 1 ./...", ""},
		{"cd x && FOO=1 timeout 30 npx autocannon http://localhost:3000", "load"},
		{"nohup k6 run load.js &", "load"},
		{"rtk wrk -t8 http://127.0.0.1:80", "load"},
		{"wrk -t8 https://staging.example.com", "unclear"},
		{"k6 --version", ""},
		{"which stress-ng", ""},
		{"pip install locust", ""},
		{"bash -c 'stress-ng --cpu 4'", "load"},
		{"npm test & npm test & npm test & npm test & npm test & npm test & npm test & npm test & wait", "load"},
		{"for i in 1 2 3 4 5 6 7 8; do npm test & done; wait", "load"},
		{"for i in $(seq 1 8); do npm test > log$i 2>&1 & done", "load"},
		{"for i in {1..8}; do node run.js $i & done", ""},
		{"for i in 1 2; do npm test & done", ""},
		{`for a in "1 x" "2 y" "3 x" "4 y"; do set -- $a; npx tsx p.ts $1 $2 & done`, ""},
		{"for i in 1 2 3 4 5 6 7 8; do npm test; done", ""},
		{"for i in {1..8}; do sleep 5 & done", ""},
		{"until curl -s localhost:3000; do sleep 1; done", ""},
		{"while true; do curl -s localhost:3000 && break; sleep 1; done", ""},
		{"while true; do :; done", "load"},
		{"while :; do echo x > /dev/null; done &", "load"},
		{"while read l; do echo $l; done < f", ""},
		{`node -e "while(true){}"`, "load"},
		{`python -c "while True: pass"`, "load"},
		{"yes > /dev/null", "load"},
		{"yes | apt install x", ""},
	} {
		check(t, c.in, false, c.want)
	}
	for _, c := range []struct{ in, want string }{
		{"while ($true) { }", "load"},
		{"1..$env:NUMBER_OF_PROCESSORS | % { Start-Job { while ($true) {} } } | Out-Null", "load"},
		{"$n = 8; $load = 1..$n | % { Start-Process powershell '-NoProfile -Command while(1){}' -PassThru }", "load"},
		{"1..8 | % { Start-Job { $end = (Get-Date).AddMinutes(2); while ((Get-Date) -lt $end) {} } }", "load"},
		{"Start-Process k6 -ArgumentList 'run x.js'", "load"},
		{"Start-Process notepad notes.md", ""},
		{"Start-Process https://example.com", ""},
		{"while (-not (Test-Path done.txt)) { Start-Sleep 1 }", ""},
		{"while ($i -lt 5) { $i++ }", ""},
		{"while ($true) { if (Test-Path x) { break }; Start-Sleep 1 }", ""},
		{"1..8 | ForEach-Object { Start-Job { while ($true) {} } }", "load"},
		{"1..8 | ForEach-Object { Start-Job { npm test } }", "load"},
		{"& stress-ng.exe --cpu 8", "load"},
		{"Select-String stress-ng README.md", ""},
		{"$env:B=if($m -eq 'base'){'yes'}else{$null}", ""},
		{"& 'stress-ng' --cpu 8", "load"},
		{"npm test", ""},
	} {
		check(t, c.in, true, c.want)
	}
}
