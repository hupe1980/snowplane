package main

import (
	"fmt"
	"os"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "schema" {
		return verifySchemas()
	}
	if len(args) == 3 && args[0] == "tag" {
		return (identity{Tag: args[1], Revision: args[2]}).validate()
	}
	if len(args) == 5 {
		id := identity{args[1], args[2]}
		switch args[0] {
		case "stage":
			return stage(id, args[3], args[4])
		case "verify":
			return verify(id, args[3], args[4])
		}
	}
	return fmt.Errorf("usage: schema | tag VERSION REVISION | (stage | verify) VERSION REVISION DIRECTORY INDEX_DIGEST")
}
