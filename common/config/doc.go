// Package config holds pman's process-wide configuration (Config), its
// path-helper methods, the PMAN_* environment variable names, and the
// config-file resolution logic. It is a leaf package so both pman and the
// pmon monitor can depend on it without a cycle.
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
// The workflow of common/kama.yaml generates ConfigPartial with its merge
// and flag methods into config.kama_partial.go and the zz_gen.*.kama_partial.go
// files. Regenerate after changing Config, from the repository root:
//
//	just kama -C common run
//
// The justfile pins the version of kama, so this package carries no
// directive for go generate.
package config
