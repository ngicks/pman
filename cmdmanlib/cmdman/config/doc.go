// Package config holds cmdman's process-wide configuration (Config), its
// path-helper methods, the CMDMAN_* environment variable names, and the
// config-file resolution logic. It is a leaf package so both cmdman and
// cmdman/monitor can depend on it without a cycle.
//
// Configuration is layered, lowest precedence first:
//
//	defaults < config file < environment < flags
//
// Each layer is a [ConfigPartial], the partial variant the partial generator
// of kamalib derives from [Config]. [Load] reads the config file and the
// environment into partials and merges every layer, the flags the caller
// passes in [LoadOption.Flags] included, through [ConfigPartial.Merge].
//
// # Generated code
//
// The workflow of cmdmanlib/kama.yaml generates ConfigPartial with its merge
// and flag methods into config.kama_partial.go and the zz_gen.*.kama_partial.go
// files. Regenerate after changing Config, from cmdmanlib:
//
//	go generate ./cmdman/config
package config

//go:generate go run github.com/ngicks/kama/kamacli/cmd/kama@v0.0.0-20261206234733-9add1e9ddbd7 -C ../.. run
