#!/bin/sh
# Shrink Alpine's Python to what yt-dlp needs. Runs in the same layer as
# "apk add", because deleting files in a later layer would not save space.
set -eu
lib=/usr/lib/python3.12
cd "$lib"

# Development tools, GUIs and test suites.
rm -rf ensurepip idlelib lib2to3 pydoc_data tkinter turtledemo turtle.py \
	unittest venv test config-3.12-* sqlite3 curses dbm
cd lib-dynload
rm -f _test* _xx* xx* _ctypes_test* _sqlite3* _curses* _dbm* _gdbm* \
	readline* ossaudiodev* _codecs_* _multibytecodec* _lsprof*
cd ..

# Python always looks for its library in /usr/lib/python312.zip first.
find . -name __pycache__ -prune -exec rm -rf {} +
python3 -B - <<'PY'
import os, py_compile, zipfile
with zipfile.ZipFile('/usr/lib/python312.zip', 'w', zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
    for root, dirs, files in os.walk('.'):
        if root == '.':
            dirs.remove('lib-dynload')
        dirs.sort()
        for name in sorted(files):
            if name.endswith('.py'):
                path = os.path.join(root, name)
                compiled = py_compile.compile(path, '/tmp/module.pyc', dfile=path[2:], doraise=True)
                archive.write(compiled, path[2:] + 'c')
os.remove('/tmp/module.pyc')
PY
# os.py marks the library directory; lib-dynload holds the C extensions.
find . -mindepth 1 -maxdepth 1 ! -name os.py ! -name lib-dynload -exec rm -rf {} +

# Libraries used only by the modules removed above, and developer programs.
rm -rf /usr/lib/libsqlite3.so* /usr/lib/libncurses* /usr/lib/libpanel* \
	/usr/lib/libformw* /usr/lib/libmenuw* /usr/lib/libreadline* \
	/usr/lib/libhistory* /usr/lib/libgdbm* /usr/lib/libmpdec++* \
	/usr/lib/libstdc++* /usr/lib/libgcc_s* \
	/etc/terminfo /usr/share/terminfo \
	/usr/bin/pydoc* /usr/bin/idle* /usr/bin/2to3*
