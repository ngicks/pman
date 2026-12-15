@0x97f3be9b6172cc00;

using Go = import "/go.capnp";
$Go.package("wire");
$Go.import("github.com/ngicks/cmdman/common/wire");

interface Monitor {
  version              @0  () -> (libraryVersion :Text, binaryVersion :Text, protocolVersion :UInt32);
  status               @1  () -> (state :Text, exitCode :Int32, pid :Int32, runtime :RuntimeState);
  stop                 @2  (signal :Int32, timeoutNanos :Int64) -> ();
  signal               @3  (signal :Int32) -> ();
  writeStdin           @4  (data :Data) -> ();
  resize               @5  (rows :UInt16, cols :UInt16) -> ();
  captureScreen        @6  (opts :CaptureOptions) -> (content :Data, unavailableReason :Text);
  setReportedStatus    @7  (status :ReportedStatus, detail :Text) -> ();
  getReportedStatus    @8  () -> (status :ReportedStatus, detail :Text);
  deleteReportedStatus @9  () -> ();
  subscribeLogs        @10 (sink :LogSink) -> ();
  watchRuntimeState    @11 (sink :RuntimeStateSink) -> ();
  ptySize              @12 () -> (rows :UInt16, cols :UInt16, ok :Bool);
}

interface LogSink {
  offset @0 (driver :Text, offset :Data) -> stream;
  line   @1 (line :LogLine) -> stream;
  done   @2 () -> ();
}

interface RuntimeStateSink {
  state @0 (state :RuntimeState) -> stream;
  done  @1 () -> ();
}

struct LogLine {
  timeUnixNanos @0 :Int64;
  stream        @1 :LogStream;
  partial       @2 :Bool;
  line          @3 :Data;
}

struct RuntimeState {
  title      @0 :Text;
  status     @1 :ReportedStatus;
  detail     @2 :Text;
  bellUnread @3 :Bool;
  cwd        @4 :Text;
}

struct CaptureOptions {
  escapes                @0 :Bool;
  altScreen              @1 :Bool;
  quiet                  @2 :Bool;
  preserveTrailingSpaces @3 :Bool;
  hasStart               @4 :Bool;
  startLine              @5 :Int32;
  startExtreme           @6 :Bool;
  hasEnd                 @7 :Bool;
  endLine                @8 :Int32;
  endExtreme             @9 :Bool;
}

enum LogStream      { unspecified @0; stdout @1; stderr @2; }
enum ReportedStatus { unspecified @0; working @1; waiting @2; done @3; }
