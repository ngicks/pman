package cmdman

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ngicks/go-common/contextkey"
	"golang.org/x/mod/semver"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/cmdmanlib/internal/libver"
	"github.com/ngicks/cmdman/common/wire"
)

// VersionSkew describes a monitor that may not speak the protocol of the
// caller: it links an older cmdmanlib than the caller does, it speaks another
// protocol version, or it does not report its version at all. A start that
// observes one still succeeds.
type VersionSkew struct {
	// CommandId is the command the monitor supervises.
	CommandId string
	// LibraryVersion is the cmdmanlib version of the caller.
	LibraryVersion string
	// Unreported is true when the monitor does not implement the Version RPC.
	// The two monitor versions are empty then.
	Unreported bool
	// MonitorLibraryVersion is the cmdmanlib version linked into the monitor.
	MonitorLibraryVersion string
	// MonitorBinaryVersion is the version of the monitor binary itself.
	MonitorBinaryVersion string
	// ProtocolVersion is the protocol version of the caller.
	ProtocolVersion uint32
	// MonitorProtocolVersion is the protocol version the monitor speaks.
	MonitorProtocolVersion uint32
}

// String describes the skew in one line.
func (v VersionSkew) String() string {
	if v.Unreported {
		return fmt.Sprintf(
			"the monitor of %s does not report its version; %s is likely older than"+
				" this cmdman (cmdmanlib %s)",
			v.CommandId, monitor.PmonBinaryName, v.LibraryVersion,
		)
	}
	if v.MonitorProtocolVersion != v.ProtocolVersion {
		return fmt.Sprintf(
			"the monitor of %s (%s %s) speaks protocol version %d, this cmdman speaks %d;"+
				" use %s and cmdman from the same release",
			v.CommandId, monitor.PmonBinaryName, v.MonitorBinaryVersion,
			v.MonitorProtocolVersion, v.ProtocolVersion, monitor.PmonBinaryName,
		)
	}
	if !semver.IsValid(v.MonitorLibraryVersion) {
		return fmt.Sprintf(
			"the monitor of %s (%s %s) links cmdmanlib %q, which is no semantic version;"+
				" this cmdman links cmdmanlib %s",
			v.CommandId, monitor.PmonBinaryName, v.MonitorBinaryVersion,
			v.MonitorLibraryVersion, v.LibraryVersion,
		)
	}
	return fmt.Sprintf(
		"the monitor of %s (%s %s) links cmdmanlib %s, older than this cmdman's"+
			" cmdmanlib %s; update %s",
		v.CommandId, monitor.PmonBinaryName, v.MonitorBinaryVersion,
		v.MonitorLibraryVersion, v.LibraryVersion, monitor.PmonBinaryName,
	)
}

// ServiceOption configures a Service at construction.
type ServiceOption func(*Service)

// WithVersionSkewHandler installs h to receive every [VersionSkew] a start
// observes. A Service with no handler only logs the skew.
func WithVersionSkewHandler(h func(ctx context.Context, skew VersionSkew)) ServiceOption {
	return func(s *Service) { s.versionSkewHandler = h }
}

// versionCheckTimeout bounds the Version RPC. A monitor that has just reached
// running answers at once, and a check that runs out only loses a warning.
const versionCheckTimeout = 2 * time.Second

// checkMonitorVersion asks the monitor of id for its versions and reports a
// skew against this library. It never fails the start: a monitor that is
// gone already, e.g. because its command exited, is only logged at debug
// level.
func (s *Service) checkMonitorVersion(ctx context.Context, st *store.Store, id string) {
	logger := contextkey.ValueSlogLoggerDefault(ctx)
	resp, err := s.monitorVersion(ctx, st, id)
	skew, warn, checkErr := monitorVersionSkew(libver.Version, wire.ProtocolVersion, resp, err)
	switch {
	case checkErr != nil:
		logger.DebugContext(ctx, "monitor version check skipped",
			slog.String("id", id), slog.String("error", checkErr.Error()))
		return
	case !warn:
		if resp.LibraryVersion != libver.Version {
			logger.DebugContext(ctx, "monitor links a newer cmdmanlib",
				slog.String("id", id),
				slog.String("library_version", libver.Version),
				slog.String("monitor_library_version", resp.LibraryVersion))
		}
		return
	}
	skew.CommandId = id
	logger.WarnContext(ctx, "monitor version skew", slog.String("detail", skew.String()))
	if s.versionSkewHandler != nil {
		s.versionSkewHandler(ctx, skew)
	}
}

func (s *Service) monitorVersion(
	ctx context.Context,
	st *store.Store,
	id string,
) (monitor.VersionInfo, error) {
	// The state read before the spawn predates the monitor, so the socket path
	// comes from a fresh read.
	_, _, stateJSON, err := s.commandState(ctx, st, id)
	if err != nil {
		return monitor.VersionInfo{}, fmt.Errorf("get command state: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, versionCheckTimeout)
	defer cancel()
	client, err := s.connectMonitor(ctx, stateJSON)
	if err != nil {
		return monitor.VersionInfo{}, err
	}
	defer client.Close()
	return client.Version(ctx)
}

// monitorVersionSkew compares what a monitor answered to the version call with
// lib, the caller's cmdmanlib version, and protocol, the caller's protocol
// version. warn reports a skew worth telling the user about: an unimplemented
// call, another protocol version, or a monitor library that is older than lib
// or no semantic version at all. checkErr reports that no comparison was
// possible, e.g. because the monitor is gone or lib itself does not parse.
func monitorVersionSkew(
	lib string,
	protocol uint32,
	resp monitor.VersionInfo,
	err error,
) (skew VersionSkew, warn bool, checkErr error) {
	skew = VersionSkew{LibraryVersion: lib, ProtocolVersion: protocol}
	if err != nil {
		if errors.Is(err, monitor.ErrUnimplemented) {
			skew.Unreported = true
			return skew, true, nil
		}
		return skew, false, err
	}
	skew.MonitorLibraryVersion = resp.LibraryVersion
	skew.MonitorBinaryVersion = resp.BinaryVersion
	skew.MonitorProtocolVersion = resp.ProtocolVersion
	if skew.MonitorProtocolVersion != protocol {
		return skew, true, nil
	}
	if !semver.IsValid(lib) {
		return skew, false, fmt.Errorf("library version %q is not a semantic version", lib)
	}
	if !semver.IsValid(skew.MonitorLibraryVersion) {
		return skew, true, nil
	}
	return skew, semver.Compare(skew.MonitorLibraryVersion, lib) < 0, nil
}
