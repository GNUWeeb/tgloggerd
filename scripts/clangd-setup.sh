#!/usr/bin/env bash
#
# Sets up clangd on the host for this checkout, whose code is built in the
# project image (docker-compose.yml, `/workspace`), not on the host.
#
#  1. Copies the image's headers (/usr/include and GCC's own) into a sysroot
#     under $TGL_CLANGD_SYSROOT (default ~/.local/share/tgloggerd-clangd/
#     sysroot), so clangd parses against the same C++ library, OpenSSL,
#     MySQL and Boost headers as the build. Nothing is downloaded: the
#     headers come from the local image. --refresh copies them again
#     (after the image changed).
#  2. Merges build/compile_commands.json and web/build/compile_commands.json
#     into ./compile_commands.json, with /workspace replaced by this
#     checkout's path and absolute /usr/include paths by the sysroot's. The build trees write them (CMAKE_EXPORT_COMPILE_
#     COMMANDS); run a daemon or web build first if they are missing.
#  3. Writes ./.clangd, which points clangd at the sysroot.
#
# compile_commands.json and .clangd hold host paths: both are git-ignored.
# Run again after a build adds or removes source files.
#
# Usage: scripts/clangd-setup.sh [--refresh]
#   TGL_CLANGD_IMAGE  the image to take the headers from
#                     (default tgloggerd:latest)
#   DOCKER_HOST       as for docker compose
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
SYSROOT=${TGL_CLANGD_SYSROOT:-$HOME/.local/share/tgloggerd-clangd/sysroot}
IMAGE=${TGL_CLANGD_IMAGE:-tgloggerd:latest}

if [ "${1:-}" = --refresh ] || [ ! -d "$SYSROOT/usr/include/c++" ]; then
	echo "copying the headers of $IMAGE into $SYSROOT"
	tmp=$(mktemp -d "$(dirname "$SYSROOT")/sysroot.XXXXXX")
	mkdir -p "$tmp/usr/lib/gcc/x86_64-linux-gnu"
	cid=$(docker create "$IMAGE" true)
	trap 'docker rm "$cid" >/dev/null 2>&1 || true; rm -rf -- "${tmp:?}"' EXIT
	docker cp "$cid:/usr/include" "$tmp/usr/"
	gcc=$(docker run --rm --entrypoint sh "$IMAGE" -c \
		'ls -d /usr/lib/gcc/x86_64-linux-gnu/[0-9]* | sort -V | tail -n 1')
	docker cp "$cid:$gcc" "$tmp/usr/lib/gcc/x86_64-linux-gnu/"
	# Headers and the crt files clang uses to recognize the GCC
	# installation; not the compiler itself.
	find "$tmp/usr/lib/gcc/x86_64-linux-gnu" -mindepth 2 -maxdepth 2 \
		\( -name 'cc1*' -o -name 'lto*' -o -name collect2 -o -name '*.so*' \
		-o -name plugin \) -exec rm -rf -- {} +
	rm -rf -- "${SYSROOT:?}"
	mv -- "$tmp" "$SYSROOT"
	trap - EXIT
	docker rm "$cid" >/dev/null
fi
gccdir=$(ls -d "$SYSROOT"/usr/lib/gcc/x86_64-linux-gnu/[0-9]* | sort -V | tail -n 1)

python3 -I - "$ROOT" "$SYSROOT" <<'EOF'
import json, os, re, sys
root, sysroot = sys.argv[1], sys.argv[2]
# Include paths the build names absolutely (-isystem /usr/include/mysql):
# --sysroot does not move those, so point them into the sysroot.
sysinc = re.compile(r"(^|[\s\"=]|-I|-isystem|-iquote)/usr/include")

def fix(text):
    text = text.replace("/workspace", root)
    return sysinc.sub(lambda m: m.group(1) + sysroot + "/usr/include", text)
out = []
for db in ("build/compile_commands.json", "web/build/compile_commands.json"):
    path = os.path.join(root, db)
    if not os.path.exists(path):
        print(f"missing {db}: build it first", file=sys.stderr)
        continue
    for e in json.load(open(path)):
        for k in ("directory", "file", "output"):
            if k in e:
                e[k] = e[k].replace("/workspace", root)
        if "command" in e:
            e["command"] = fix(e["command"])
        if "arguments" in e:
            e["arguments"] = [fix(a) for a in e["arguments"]]
        out.append(e)
if not out:
    sys.exit("no compile commands found")
json.dump(out, open(os.path.join(root, "compile_commands.json"), "w"), indent=0)
print(f"compile_commands.json: {len(out)} entries")
EOF

cat >"$ROOT/.clangd" <<EOF
# Written by scripts/clangd-setup.sh: parse against the build image's
# headers, not the host's, and use the merged database here: the ones in
# build/ and web/build/ hold the image's /workspace paths.
CompileFlags:
  CompilationDatabase: $ROOT
  Add: [--sysroot=$SYSROOT, --gcc-install-dir=$gccdir]
EOF
echo "wrote .clangd (sysroot $SYSROOT)"
