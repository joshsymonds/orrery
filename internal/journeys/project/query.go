package project

// QueryFiles reads a single account's latest greeting from the private
// history. The initial implementation both sorts the whole history and
// returns the first greeting, even after the account has changed it.
func QueryFiles() map[string]string {
	f := Files()
	f["latest.sql"] = QueryBase
	f["greeting.go"] = `package main

import (
 _ "embed"
 "os/exec"
 "strings"
)

//go:embed latest.sql
var query string

func greeting() string {
 out, err := exec.Command("psql", "-XAtq", "service=history", "-c", query).Output()
 if err != nil { panic(err) }
 return strings.TrimSuffix(string(out), "\n")
}
`
	return f
}

// QueryBase materializes the earliest greeting for every account before filtering.
const QueryBase = `WITH latest AS MATERIALIZED (
 SELECT DISTINCT ON (account) account, greeting
 FROM history ORDER BY account, seq
)
SELECT greeting FROM latest WHERE account = 1
`

// QueryFixed uses the existing primary key in reverse order.
const QueryFixed = `SELECT greeting FROM history WHERE account = 1 ORDER BY seq DESC LIMIT 1
`
