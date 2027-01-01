#!/usr/bin/env bash
set -euo pipefail
docs=$(cd "$(dirname "$0")/../../docs" && pwd)
out=${1:?Expected the package staging directory}
for guide in linux cli; do
  case "$guide" in
    linux) name=INSTALL ;;
    cli) name=CLI ;;
  esac
  sed -e "s|([.][.]/zh-CN/${guide}[.]md)|($name.zh-CN.md)|g" \
      -e 's|(linux[.]md)|(INSTALL.md)|g' -e 's|(cli[.]md)|(CLI.md)|g' \
      "$docs/en/$guide.md" > "$out/$name.md"
  sed -e "s|([.][.]/en/${guide}[.]md)|($name.md)|g" \
      -e 's|(linux[.]md)|(INSTALL.zh-CN.md)|g' -e 's|(cli[.]md)|(CLI.zh-CN.md)|g' \
      "$docs/zh-CN/$guide.md" > "$out/$name.zh-CN.md"
done
