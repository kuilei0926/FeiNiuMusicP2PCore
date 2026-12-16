#!/bin/sh
set -eu
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
cd "$SRCROOT/../native/fn_p2p"
helper="$TARGET_BUILD_DIR/$EXECUTABLE_FOLDER_PATH/fn-p2p"
go run ./tools/build -target desktop -out "$helper"
if [ "${CODE_SIGNING_ALLOWED:-NO}" = "YES" ] && [ -n "${EXPANDED_CODE_SIGN_IDENTITY:-}" ]; then
  /usr/bin/codesign --force --sign "$EXPANDED_CODE_SIGN_IDENTITY" --options runtime "$helper"
fi
