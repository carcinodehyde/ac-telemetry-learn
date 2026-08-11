# AC Telemetry Learn in Go

## Commands

```bash
GOOS=windows GOARCH=amd64 go build -o aclog.exe ./cmd/aclog   # recorder  (Windows only)
GOOS=windows GOARCH=amd64 go build -o acview.exe ./cmd/acview # live viewer
```

## Usage

```bash
.\aclog.exe -out data\lap.csv -flush 200ms

# on another terminal
.\acview.exe data\lap.csv
```