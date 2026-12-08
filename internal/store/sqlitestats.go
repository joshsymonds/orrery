package store

/*
#cgo libsqlite3 LDFLAGS: -lsqlite3

// The next line keys this package's cgo output by its directory. cgo writes the source path into the generated files'
// //line directives, and under -trimpath the shared build cache keys those files without it, so a checkout could be
// handed the output another checkout compiled, naming a file that checkout may have deleted. cgo already adds
// -I${SRCDIR}, so the flag changes nothing it compiles. CONTRIBUTING.md has the detail.
#cgo CFLAGS: -I${SRCDIR}

// SQLite's own declarations of the two calls this file makes. The driver's bundled sqlite3.h is not on this package's
// include path, and a system header may be absent, so they are declared here. They are weak, so this package links
// alone, where neither the driver's amalgamation nor a system library is present, and resolve in the linked binary,
// which always holds one of the two.
extern int sqlite3_config(int, ...) __attribute__((weak));
extern long long sqlite3_memory_used(void) __attribute__((weak));

// SQLITE_CONFIG_MEMSTATUS, from sqlite3.h.
#define ORRERY_SQLITE_CONFIG_MEMSTATUS 9

// orrery_sqlite_statistics_off returns sqlite3_config's result, SQLITE_OK when the statistics are off, and -1 when the
// binary holds no SQLite.
static int orrery_sqlite_statistics_off(void) {
	if (!sqlite3_config) {
		return -1;
	}
	return sqlite3_config(ORRERY_SQLITE_CONFIG_MEMSTATUS, 0);
}

static long long orrery_sqlite_memory_used(void) {
	if (!sqlite3_memory_used) {
		return -1;
	}
	return sqlite3_memory_used();
}
*/
import "C"

// SQLite's memory statistics are turned off as the package is initialized, before any connection can start the
// library, which is the only time SQLite takes the setting. With them on, every allocation and free in SQLite, on every
// connection of the process, takes one process-wide mutex to count its bytes. Parsing a schema allocates heavily, so
// connections that open, migrate or close at the same time queue on that mutex in the kernel, and the queueing grows
// with the cores the process runs on: it was most of the CPU time of every test binary that opens stores in parallel.
// Nothing reads the statistics. The store sets no soft or hard heap limit, the SQLite features that need them.
var _ = C.orrery_sqlite_statistics_off()

// sqliteMemoryUsed returns the bytes SQLite counts as allocated, which stay 0 while its memory statistics are off, or
// -1 when the binary holds no SQLite.
func sqliteMemoryUsed() int64 {
	return int64(C.orrery_sqlite_memory_used())
}
