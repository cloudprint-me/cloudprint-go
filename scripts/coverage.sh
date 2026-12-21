#!/bin/sh
set -eu

go test -covermode=atomic -coverprofile=coverage.out ./...
report=$(go tool cover -func=coverage.out)
printf '%s\n' "$report" | tail -n 1

# Compare exact statement counts. go tool cover rounds to one decimal place.
awk '
    NR > 1 {
        total += $(NF-1)
        if ($NF > 0) covered += $(NF-1)
    }
    END {
        if (!total || covered * 100 < total * 85) {
            printf "Coverage below 85%%: %d of %d statements covered\n", covered, total
            exit 1
        }
    }
' coverage.out
