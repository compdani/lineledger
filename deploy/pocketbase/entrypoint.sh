#!/bin/sh
set -eu

if [ "$#" -eq 1 ] && [ "$1" = serve ]; then
    set -- serve --http=0.0.0.0:8090 \
        "--dir=${RAILWAY_VOLUME_MOUNT_PATH:-/pb/pb_data}" --dev=false \
        --encryptionEnv=LINELEDGER_PB_SETTINGS_KEY
fi

exec /pb/pocketbase "$@"
