#!/usr/bin/env bash

# Publishes a TA v2 package to Splunk Base.
#
# Required environment variables:
#   SPLUNKBASE_USERNAME - Username for the Splunk API user
#   SPLUNKBASE_PASSWORD - Password used to obtain an AppInspect JWT
#   APP_ID              - Splunk Base application ID
#   TA_PACKAGE          - Path to the .tgz package to publish
#   VERSION_TAG         - Version tag for release notes (e.g. v0.148.0)
#.  APP_NAME            - Splunk Base Application name
#
# Optional environment variables:
#   SUPPORTED_SPLUNK_VERSIONS_FOR_COLLECTOR_TA - Overrides the default list of
#                         Splunk platform versions declared as supported for
#                         the release. Splunkbase rejects versions it doesn't
#                         recognize (HTTP 400, "Not a valid Splunk version"),
#                         so use this to adjust the list without editing the
#                         script, e.g. when Splunkbase drops support for an
#                         older version or hasn't added a newer one yet.

set -euo pipefail

DEFAULT_SPLUNK_VERSIONS="9.0,9.1,9.2,9.3,9.4,10.0,10.1,10.2,10.3,10.4,10.5,10.6,10.7,10.8,10.9"
SPLUNK_VERSIONS="${SUPPORTED_SPLUNK_VERSIONS_FOR_COLLECTOR_TA:-${DEFAULT_SPLUNK_VERSIONS}}"
MAX_WAIT_SECONDS=600
POLL_INTERVAL=10

# Performs a curl request, capturing the HTTP status code in CURL_JSON_HTTP_CODE
# and the response body in CURL_JSON_BODY, and always prints the body in a
# pretty format so API error messages (e.g. validation failures) are visible
# in the job log instead of being silently discarded.
curl_json() {
    local body_file
    body_file=$(mktemp)

    if ! CURL_JSON_HTTP_CODE=$(curl -sS -o "${body_file}" -w '%{http_code}' "$@"); then
        rm -f "${body_file}"
        return 1
    fi

    CURL_JSON_BODY=$(cat "${body_file}")
    rm -f "${body_file}"

    echo "--- Response body (HTTP ${CURL_JSON_HTTP_CODE}) ---"
    if ! jq '.' <<< "${CURL_JSON_BODY}" 2>/dev/null; then
        echo "${CURL_JSON_BODY}"
    fi
}

if [ ! -f "${TA_PACKAGE}" ]; then
    echo "Package file not found: ${TA_PACKAGE}"
    exit 1
fi

if ! abs_path=$(realpath "${TA_PACKAGE}"); then
    echo "Failed to resolve path for ${TA_PACKAGE}"
    exit 1
fi
file_name=$(basename "${TA_PACKAGE}")

# Splunkbase Release API calls use the JWT returned by the Splunk API login
# endpoint. Keep the login response out of the job log because it contains the
# token used to authorize all subsequent requests.
: "${SPLUNKBASE_USERNAME:?SPLUNKBASE_USERNAME must be set}"
: "${SPLUNKBASE_PASSWORD:?SPLUNKBASE_PASSWORD must be set}"
echo "Authenticating with the Splunk API..."
login_body_file=$(mktemp)
if ! login_http_code=$(curl -sS -o "${login_body_file}" -w '%{http_code}' \
    --user "${SPLUNKBASE_USERNAME}:${SPLUNKBASE_PASSWORD}" \
    --request GET "https://api.splunk.com/2.0/rest/login/splunk"); then
    rm -f "${login_body_file}"
    echo "Splunk API login request failed"
    exit 1
fi
login_response=$(cat "${login_body_file}")
rm -f "${login_body_file}"
if [ "${login_http_code}" -lt 200 ] || [ "${login_http_code}" -ge 300 ]; then
    echo "Splunk API login returned HTTP ${login_http_code}"
    if ! jq '.' <<< "${login_response}" 2>/dev/null; then
        echo "${login_response}"
    fi
    exit 1
fi

if ! SPLUNKBASE_JWT=$(jq -er '.data.token | strings | select(length > 0)' <<< "${login_response}"); then
    echo "Failed to get JWT from Splunk API login response"
    exit 1
fi

echo "--- Processing ${file_name} ---"

# Step 1: Upload package and capture the returned id
echo "Step 1: Uploading ${file_name}..."
if ! curl_json -H "Authorization: Bearer ${SPLUNKBASE_JWT}" \
    --request POST "https://splunkbase.splunk.com/api/v1/app/${APP_ID}/new_release" \
    -F "files[]=@${abs_path}" \
    -F "filename=${file_name}" \
    -F "splunk_versions=${SPLUNK_VERSIONS}" \
    -F "visibility=false"; then
    echo "Upload request failed for ${file_name}"
    exit 1
fi
if [ "${CURL_JSON_HTTP_CODE}" -lt 200 ] || [ "${CURL_JSON_HTTP_CODE}" -ge 300 ]; then
    echo "Upload request returned HTTP ${CURL_JSON_HTTP_CODE} for ${file_name}"
    exit 1
fi
response="${CURL_JSON_BODY}"

if ! id=$(echo "$response" | jq -r '.id'); then
    echo "Failed to parse upload response for ${file_name}: ${response}"
    exit 1
fi
if [ -z "$id" ] || [ "$id" = "null" ]; then
    echo "Failed to get id from response: ${response}"
    exit 1
fi
echo "Uploaded ${file_name} with id: ${id}"

# Step 2: Poll until result is "pass" or timeout after 10 minutes
echo "Step 2: Waiting for id ${id} to pass validation..."
start_time=$(date +%s)
release_file=""
validation_ok=1

while true; do
    current_time=$(date +%s)
    elapsed=$((current_time - start_time))

    if [ "$elapsed" -ge "$MAX_WAIT_SECONDS" ]; then
        echo "Timeout waiting for id ${id} after ${MAX_WAIT_SECONDS} seconds"
        validation_ok=0
        break
    fi

    if ! curl_json -H "Authorization: Bearer ${SPLUNKBASE_JWT}" \
        --request GET "https://splunkbase.splunk.com/api/v1/package/${id}/"; then
        echo "Polling request failed for id ${id}"
        validation_ok=0
        break
    fi
    if [ "${CURL_JSON_HTTP_CODE}" -lt 200 ] || [ "${CURL_JSON_HTTP_CODE}" -ge 300 ]; then
        echo "Polling request returned HTTP ${CURL_JSON_HTTP_CODE} for id ${id}"
        validation_ok=0
        break
    fi
    response="${CURL_JSON_BODY}"

    if ! result=$(echo "$response" | jq -r '.result'); then
        echo "Failed to parse validation response for id ${id}: ${response}"
        validation_ok=0
        break
    fi
    echo "  id ${id}: result=${result} (${elapsed}s elapsed)"

    if [ "$result" = "pass" ]; then
        if ! release_file=$(echo "$response" | jq -r '.message.release_file'); then
            echo "Failed to parse release_file for id ${id}: ${response}"
            validation_ok=0
            break
        fi
        if [ -z "$release_file" ] || [ "$release_file" = "null" ]; then
            echo "Failed to get release_file from response: ${response}"
            validation_ok=0
        else
            echo "  id ${id}: passed, release_file=${release_file}"
        fi
        break
    fi

    case "$result" in
        fail|failed|error)
            if ! error_details=$(echo "$response" | jq -r '
                .message.error? // .message.details? // .message? // .error? // .details? // empty
            ' 2>/dev/null); then
                error_details="$response"
            fi
            if [ -z "$error_details" ] || [ "$error_details" = "null" ]; then
                error_details="$response"
            fi
            echo "Validation failed for id ${id}: ${error_details}"
            validation_ok=0
            break
            ;;
    esac

    sleep "$POLL_INTERVAL"
done

if [ "$validation_ok" -eq 0 ]; then
    exit 1
fi

# Step 3: Update release notes
echo "Step 3: Updating release notes for release_file ${release_file}..."
if ! curl_json -H "Authorization: Bearer ${SPLUNKBASE_JWT}" \
    --request PUT "https://splunkbase.splunk.com/api/v2/apps/${APP_ID}/releases/${release_file}/" \
    --json "{\"public\":true,\"release_notes\": \"${APP_NAME} ${VERSION_TAG}\\n\\n[Release Notes](https://github.com/signalfx/splunk-otel-collector/releases/tag/${VERSION_TAG})\"}"; then
    echo "Failed to update release notes for ${file_name}"
    exit 1
fi
if [ "${CURL_JSON_HTTP_CODE}" -lt 200 ] || [ "${CURL_JSON_HTTP_CODE}" -ge 300 ]; then
    echo "Update release notes request returned HTTP ${CURL_JSON_HTTP_CODE} for ${file_name}"
    exit 1
fi
echo "Updated release notes for ${file_name} (release_file: ${release_file})"

# Step 4: Make the latest release the default version for the app
echo "Step 4: Setting release_file ${release_file} as default version for app ${APP_ID}..."
if ! curl_json -H "Authorization: Bearer ${SPLUNKBASE_JWT}" \
    --request PATCH "https://splunkbase.splunk.com/api/v2/apps/${APP_ID}/" \
    --json "{\"latest_release\": ${release_file}}"; then
    echo "Failed to set default version for ${file_name}"
    exit 1
fi
if [ "${CURL_JSON_HTTP_CODE}" -lt 200 ] || [ "${CURL_JSON_HTTP_CODE}" -ge 300 ]; then
    echo "Set default version request returned HTTP ${CURL_JSON_HTTP_CODE} for ${file_name}"
    exit 1
fi
echo "Set ${release_file} as default version for app ${APP_ID}"

echo "--- Done with ${file_name} ---"
