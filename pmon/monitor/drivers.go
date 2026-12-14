package monitor

// The monitor opens the log driver a command names through the logdriver
// registry, and model.DefaultLogDriver is k8s-file. Nothing else the monitor
// imports registers that driver, so this import does.
import _ "github.com/ngicks/cmdman/common/logdriver/k8sfile"
