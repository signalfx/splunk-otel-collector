#!/bin/bash

set -eo pipefail

# Script to prepare changelog for a new release
# Usage: ./prepare-changelog.sh <version>

if [ $# -eq 0 ]; then
    echo "Usage: $0 <version>"
    echo "Example: $0 v0.133.0"
    exit 1
fi

VERSION="$1"
TEMP_DIR=$(mktemp -d)
CHANGELOG_FILE="CHANGELOG.md"

# Category headers
HEADER_BREAKING="### 🛑 Breaking changes 🛑"
HEADER_DEPRECATIONS="### 🚩 Deprecations 🚩"
HEADER_NEW_COMPONENTS="### 🚀 New components 🚀"
HEADER_ENHANCEMENTS="### 💡 Enhancements 💡"
HEADER_BUG_FIXES="### 🧰 Bug fixes 🧰"
PREPARED_INTRO="This Splunk OpenTelemetry Collector release includes changes from the [opentelemetry-collector"

# Determine whether a GitHub number identifies a PR or issue.
determine_github_pr_or_issue() {
    local repo_url="$1"
    local number="$2"
    
    # Check if /pull/X redirects to /issues/X (meaning it's an issue, not a PR)
    local redirect
    redirect=$(curl -I -s "$repo_url/pull/$number" 2>/dev/null | grep -i "^location:" | cut -d' ' -f2 | tr -d '\r' || true)
    
    # If it redirects to /issues/, then it's an issue
    if [[ "$redirect" == *"/issues/"* ]]; then
        echo "issues"
        return
    fi
    
    # Otherwise, assume it's a PR
    echo "pull"
}

# Format PR and issue references as GitHub links.
format_github_pr_issue_links() {
    local content="$1"
    local repo_url="$2"

    # Extract all (#12345) patterns and convert them one by one
    local result="$content"
    
    # Find all (#number) patterns
    local numbers
    numbers=$(echo "$content" | grep -oE '\(#[0-9]+((, ?#[0-9]+)?)*\)' | grep -oE '[0-9]+' | sort -u)

    for number in $numbers; do
        local type
        type=$(determine_github_pr_or_issue "$repo_url" "$number")

        # Replace #number with proper markdown link
        # \([^0-9]\) - This is a capture group to ensure sed ONLY matches the given number. This avoids matching
        # numbers that are part of larger numbers (e.g., #123 should not match #1234).
        result=$(echo "$result" | sed "s|#$number\([^0-9]\)|[#$number]($repo_url/$type/$number)\1|g")
    done

    echo "$result"
}

# Fetch and format upstream changelog entries for the requested version.
fetch_and_format_upstream_changelog_entries() {
    local repo_url="$1"
    local prefix="$2"
    local version="$3"

    # Download the changelog
    local changelog_url="$repo_url/raw/main/CHANGELOG.md"
    local temp_changelog
    temp_changelog="$TEMP_DIR/$(basename "$repo_url")_changelog.md"

    if ! curl -L -s -o "$temp_changelog" "$changelog_url"; then
        echo "Error: Failed to download changelog from $repo_url" >&2
        return 1
    fi

    # Extract entries for the specific version (handle both "## v0.132.0" and "## v1.38.0/v0.132.0" formats)
    local escaped_version="${version//\./\\.}"
    local entries
    entries=$(sed -E -n "/^## .*${escaped_version}/,/^(## |<!-- previous-version -->)/p" "$temp_changelog" | sed '$d' | tail -n +3)

    if [ -z "$entries" ]; then
        echo "Warning: No entries found for version $version in $repo_url" >&2
        return 0
    fi

    # Add prefix to each entry
    local prefixed_entries=""
    while IFS= read -r line; do
        if [[ "$line" =~ ^-[[:space:]] ]]; then
            prefixed_entries="$prefixed_entries- ($prefix) ${line:2}"$'\n'
        elif [[ "$line" =~ ^###[[:space:]] ]]; then
            prefixed_entries="$prefixed_entries$line"$'\n'
        elif [ -n "$line" ]; then
            prefixed_entries="$prefixed_entries$line"$'\n'
        else
            prefixed_entries="$prefixed_entries"$'\n'
        fi
    done <<< "$entries"

    # Format PR and issue references as GitHub links.
    prefixed_entries=$(format_github_pr_issue_links "$prefixed_entries" "$repo_url")

    echo "$prefixed_entries"
}

# Render local entries for an existing release without changing CHANGELOG.md.
render_local_changelog_entries() {
    local generated_entries
    local version="$1"

    if ! command -v chloggen >/dev/null 2>&1; then
        echo "Error: chloggen is required to prepare local changelog entries" >&2
        return 1
    fi

    generated_entries=$(chloggen update --dry --version "$version") || return $?
    awk -v section="## $version" '
        # Keep the generated changelog section for the requested version.
        $0 == section { in_section = 1; next }
        in_section && /^## / { exit }
        in_section { print }
    ' <<< "$generated_entries"
}

# Extract category content while retaining blank lines between entries.
extract_category_content() {
    local content="$1"
    local header="$2"

    # Use awk to handle special characters in headers properly
    awk -v header="$header" '
    BEGIN { in_section = 0 }
    # Start at the requested category and stop at the next category.
    $0 == header { in_section = 1; found = 1; next }
    /^### / && in_section { exit }
    # Keep entry text and its internal blank lines.
    in_section && NF > 0 { found_content = 1; print; next }
    in_section && found_content && $0 == "" { print }
    END { if (found && !found_content) print "" }
    ' <<< "$content"
}

# Extract local entries from the section generated by chloggen for a new release.
extract_new_release_splunk_entries() {
    extract_splunk_changelog_entries "$1" "new_release"
}

# Extract local entries from an existing section that may contain upstream entries.
extract_existing_splunk_entries() {
    extract_splunk_changelog_entries "$1" "existing_section"
}

# Extract Splunk entries according to whether the section is newly generated or mixed.
extract_splunk_changelog_entries() {
    local content="$1"
    local extraction_mode="$2"

    awk -v mode="$extraction_mode" '
        # Store the finished bullet only when it is a local Splunk entry.
        function record_current_local_changelog_entry(position) {
            # Chloggen output for a new release contains local entries only.
            if (mode == "new_release" && category != "" && entry ~ /^- / && entry !~ /^- \(Splunk\) /) {
                sub(/^- /, "- (Splunk) ", entry)
            # Existing sections may contain upstream entries, so only label unprefixed bullets.
            } else if (category != "" && entry ~ /^- / && entry !~ /^- \([^)]*\) /) {
                sub(/^- /, "- (Splunk) ", entry)
            }
            if (entry ~ /^- \(Splunk\) / && category != "") {
                # Keep category headings once, in their original order.
                if (!(category in category_positions)) {
                    category_order[++category_count] = category
                    category_positions[category] = category_count
                }
                position = category_positions[category]
                category_entries[position] = category_entries[position] entry "\n"
            }
            entry = ""
        }
        # A heading or top-level bullet closes the previous entry.
        /^### / { record_current_local_changelog_entry(); category = $0; next }
        /^- / { record_current_local_changelog_entry(); entry = $0; next }
        # Preserve subtext and blank lines as part of the current entry.
        entry != "" { entry = entry "\n" $0 }
        END {
            # Save the final entry and print entries grouped by category.
            record_current_local_changelog_entry()
            for (position = 1; position <= category_count; position++) {
                print category_order[position]
                print ""
                printf "%s", category_entries[position]
                print ""
            }
        }
    ' <<< "$content"
}

# Write entries for each category to separate temporary files.
split_changelog_entries_by_category() {
    local content="$1"
    local temp_dir
    temp_dir=$(mktemp -d)

    # Extract category entries using their headings.
    extract_category_content "$content" "$HEADER_BREAKING" > "$temp_dir/breaking" 2>/dev/null || true
    extract_category_content "$content" "$HEADER_DEPRECATIONS" > "$temp_dir/deprecations" 2>/dev/null || true
    extract_category_content "$content" "$HEADER_NEW_COMPONENTS" > "$temp_dir/new_components" 2>/dev/null || true
    extract_category_content "$content" "$HEADER_ENHANCEMENTS" > "$temp_dir/enhancements" 2>/dev/null || true
    extract_category_content "$content" "$HEADER_BUG_FIXES" > "$temp_dir/bug_fixes" 2>/dev/null || true

    echo "$temp_dir"
}

# Merge Splunk, Core, and Contrib entries under their category headings.
merge_entries_by_category() {
    local splunk_entries="$1"
    local core_entries="$2"
    local contrib_entries="$3"

    # Split each source's entries into category files.
    local splunk_dir
    splunk_dir=$(split_changelog_entries_by_category "$splunk_entries")
    local core_dir
    core_dir=$(split_changelog_entries_by_category "$core_entries")
    local contrib_dir
    contrib_dir=$(split_changelog_entries_by_category "$contrib_entries")

    # Standard category order
    local categories=(
        "breaking"
        "deprecations"
        "new_components"
        "enhancements"
        "bug_fixes"
    )

    local result=""

    # For each category, merge entries in order: Splunk, Core, Contrib
    for category in "${categories[@]}"; do
        local category_content=""
        local has_entries=false

        # Add Splunk entries for this category
        if [ -f "$splunk_dir/$category" ]; then
            category_content+="$(cat "$splunk_dir/$category")"
            has_entries=true
        fi

        # Add Core entries for this category
        if [ -f "$core_dir/$category" ]; then
            [ -n "$category_content" ] && category_content+=$'\n'
            category_content+="$(cat "$core_dir/$category")"
            has_entries=true
        fi

        # Add Contrib entries for this category
        if [ -f "$contrib_dir/$category" ]; then
            [ -n "$category_content" ] && category_content+=$'\n'
            category_content+="$(cat "$contrib_dir/$category")"
            has_entries=true
        fi

        # If we have entries for this category, add the header and content
        if [ "$has_entries" = true ]; then
            [ -n "$result" ] && result+=$'\n'
            case "$category" in
                "breaking")
                    result+="$HEADER_BREAKING"$'\n\n'
                    ;;
                "deprecations")
                    result+="$HEADER_DEPRECATIONS"$'\n\n'
                    ;;
                "new_components")
                    result+="$HEADER_NEW_COMPONENTS"$'\n\n'
                    ;;
                "enhancements")
                    result+="$HEADER_ENHANCEMENTS"$'\n\n'
                    ;;
                "bug_fixes")
                    result+="$HEADER_BUG_FIXES"$'\n\n'
                    ;;
            esac
            result+="$category_content"$'\n'
        fi
    done

    # Remove category temp directories.
    rm -rf "$splunk_dir" "$core_dir" "$contrib_dir"

    echo "$result"
}

# Merge existing and new local changelog entries under one category heading.
merge_local_entries_by_category() {
    local categories=(
        "$HEADER_BREAKING"
        "$HEADER_DEPRECATIONS"
        "$HEADER_NEW_COMPONENTS"
        "$HEADER_ENHANCEMENTS"
        "$HEADER_BUG_FIXES"
    )
    local category
    local existing_entries
    local merged_entries=""
    local new_entries

    for category in "${categories[@]}"; do
        existing_entries=$(extract_category_content "$1" "$category")
        new_entries=$(extract_category_content "$2" "$category")
        if [ -n "$existing_entries" ] || [ -n "$new_entries" ]; then
            [ -n "$merged_entries" ] && merged_entries+=$'\n'
            merged_entries+="$category"$'\n\n'
            if [ -n "$existing_entries" ]; then
                merged_entries+="$existing_entries"
            fi
            if [ -n "$existing_entries" ] && [ -n "$new_entries" ]; then
                merged_entries+=$'\n'
            fi
            if [ -n "$new_entries" ]; then
                merged_entries+="$new_entries"
            fi
            merged_entries+=$'\n'
        fi
    done

    printf '%s' "$merged_entries"
}

# Replace this release section or insert it at the next-version marker.
replace_version_section() {
    local current_changelog="$1"
    local replacement_content="$3"
    local replacement_file
    local status
    local target_exists=0
    local version="$2"
    replacement_file=$(mktemp)
    # Replace an existing section or insert a new one after the marker.
    if awk -v target="## $version" '$0 == target { found = 1 } END { exit !found }' <<< "$current_changelog"; then
        target_exists=1
    fi
    {
        echo "## $version"
        echo
        echo "$replacement_content"
    } > "$replacement_file"

    # Propagate awk failures after cleaning up its temporary file.
    awk \
        -v target="## $version" \
        -v target_exists="$target_exists" \
        -v replacement="$replacement_file" '
        # Write the replacement section from its temporary file.
        function write_replacement_section() {
            while ((getline line < replacement) > 0) print line
            close(replacement)
        }
        # Replace an existing version section, then skip its old contents.
        $0 == target {
            found = 1
            skip_old_section = 1
            write_replacement_section()
            next
        }
        # Preserve the original spacing before the next version heading.
        skip_old_section && /^## / {
            printf "%s", section_spacing
            section_spacing = ""
            skip_old_section = 0
        }
        # Track only trailing blank lines from the replaced section.
        skip_old_section {
            if ($0 == "") section_spacing = section_spacing "\n"
            else section_spacing = ""
            next
        }
        # If this version is new, insert it below the next-version marker.
        !target_exists && $0 == "<!-- next version -->" {
            print
            print ""
            write_replacement_section()
            inserted = 1
            next
        }
        # Keep all lines outside the replaced section.
        !skip_old_section { print }
        END {
            # Fail instead of returning an unchanged changelog when no insertion point exists.
            if (!found && !inserted) {
                print "Error: could not find the next-version marker in CHANGELOG.md" > "/dev/stderr"
                exit 1
            }
        }
    ' <<< "$current_changelog" || {
        status=$?
        rm -f "$replacement_file"
        return "$status"
    }
    rm -f "$replacement_file"
}

# Insert new Splunk changelog entries by category in the prepared release.
insert_new_splunk_entries_into_prepared_release() {
    local candidate_content="$2"
    local candidate_file
    local output_file
    local version="$1"
    candidate_file=$(mktemp)
    output_file=$(mktemp)
    printf '%s\n' "$candidate_content" > "$candidate_file"

    awk \
        -v target="## $version" \
        -v breaking="$HEADER_BREAKING" \
        -v deprecations="$HEADER_DEPRECATIONS" \
        -v new_components="$HEADER_NEW_COMPONENTS" \
        -v enhancements="$HEADER_ENHANCEMENTS" \
        -v bug_fixes="$HEADER_BUG_FIXES" '
        BEGIN {
            headers[1] = breaking
            headers[2] = deprecations
            headers[3] = new_components
            headers[4] = enhancements
            headers[5] = bug_fixes
        }
        # Buffer new entries under their changelog category.
        FILENAME == ARGV[1] {
            if (/^### /) {
                candidate_header = $0
                candidate_order[++candidate_count] = candidate_header
                next
            }
            if (candidate_header != "") candidate_entries[candidate_header] = candidate_entries[candidate_header] $0 "\n"
            next
        }
        # Return the position for a changelog category.
        function get_category_order(header, item_number) {
            for (item_number = 1; item_number <= 5; item_number++) if (headers[item_number] == header) return item_number
            return 6
        }
        # Print buffered entries without trailing blank lines.
        function print_category_entries(header, block, line_count, line_number) {
            if (candidate_entries[header] == "") return
            block = candidate_entries[header]
            line_count = split(block, block_lines, "\n")
            while (line_count > 0 && block_lines[line_count] == "") line_count--
            for (line_number = 1; line_number <= line_count; line_number++) print block_lines[line_number]
            delete candidate_entries[header]
        }
        # Add a category heading that does not exist in the prepared changelog.
        function print_new_category(header) {
            if (candidate_entries[header] == "") return
            print ""
            print header
            print ""
            print_category_entries(header)
            print ""
        }
        # Print new categories before the next later category.
        function print_categories_before_current(rank, item_number, header) {
            for (item_number = 1; item_number <= 5; item_number++) {
                header = headers[item_number]
                if (item_number < rank && candidate_entries[header] != "") print_new_category(header)
            }
        }
        # Print candidate categories left after scanning the prepared section.
        function print_remaining_categories(item_number, header) {
            for (item_number = 1; item_number <= candidate_count; item_number++) {
                header = candidate_order[item_number]
                print_new_category(header)
            }
        }
        # Enter the version section and place entries beside matching headings.
        $0 == target { in_target = 1; found = 1; print; next }
        in_target && pending_header != "" {
            if ($0 == "") {
                print
                print_category_entries(pending_header)
                pending_header = ""
                next
            }
            print ""
            print_category_entries(pending_header)
            pending_header = ""
        }
        in_target && /^## / {
            print_remaining_categories()
            in_target = 0
            print
            next
        }
        in_target && /^### / {
            print_categories_before_current(get_category_order($0))
            print
            if (candidate_entries[$0] != "") pending_header = $0
            next
        }
        { print }
        END {
            # Report a missing target section instead of silently dropping entries.
            if (!found) {
                print "Error: could not find the prepared version section in CHANGELOG.md" > "/dev/stderr"
                exit 1
            }
            if (in_target) {
                if (pending_header != "") print_category_entries(pending_header)
                print_remaining_categories()
            }
        }
    ' "$candidate_file" "$CHANGELOG_FILE" > "$output_file"

    cat "$output_file" > "$CHANGELOG_FILE"
    rm -f "$candidate_file" "$output_file"
}

# Delete processed `.chloggen` YAML files after merging their entries.
delete_processed_changelog_files() {
    find .chloggen -maxdepth 1 -type f -name '*.yaml' ! -name 'TEMPLATE.yaml' -delete
}

# Reduce each run of blank lines in CHANGELOG.md to at most one blank line.
normalize_changelog_spacing() {
    local normalized_file
    local status
    normalized_file=$(mktemp)

    awk '
        NF { blank_line = 0; print; next }
        !blank_line { print ""; blank_line = 1 }
    ' "$CHANGELOG_FILE" > "$normalized_file" || {
        status=$?
        rm -f "$normalized_file"
        return "$status"
    }

    cat "$normalized_file" > "$CHANGELOG_FILE" || {
        status=$?
        rm -f "$normalized_file"
        return "$status"
    }
    rm -f "$normalized_file"
}

prepare_release_changelog() {
    if [ ! -f "$CHANGELOG_FILE" ]; then
        echo "Error: CHANGELOG.md not found" >&2
        exit 1
    fi
    local current_changelog
    current_changelog=$(cat "$CHANGELOG_FILE")

    local section_exists
    local existing_section
    local local_entries
    local splunk_entries
    section_exists=$(awk -v section="## $VERSION" '$0 == section { found = 1 } END { print found + 0 }' <<< "$current_changelog")
    existing_section=$(awk -v section="## $VERSION" '
        # Collect the requested changelog section, if it already exists.
        $0 == section { in_section = 1; next }
        in_section && /^## / { exit }
        in_section { print }
    ' <<< "$current_changelog")

    if [ "$section_exists" -eq 0 ]; then
        # Let chloggen create a new release section and consume its source files.
        chloggen update --version "$VERSION"
        current_changelog=$(cat "$CHANGELOG_FILE")
        existing_section=$(awk -v section="## $VERSION" '
            $0 == section { in_section = 1; next }
            in_section && /^## / { exit }
            in_section { print }
        ' <<< "$current_changelog")
        splunk_entries=$(extract_new_release_splunk_entries "$existing_section")
    else
        # Render only new entries so the existing release section can be updated in place.
        local_entries=$(render_local_changelog_entries "$VERSION")
        splunk_entries=$(printf '%s\n' "$local_entries" | sed 's/^- /- (Splunk) /')
    fi
    splunk_entries=$(format_github_pr_issue_links "$splunk_entries" "https://github.com/signalfx/splunk-otel-collector")

    # A prepared section is updated in place; its new source files are removed after merging.
    if [[ "$existing_section" == *"$PREPARED_INTRO"* ]]; then
        if [ -z "$(printf '%s' "$splunk_entries" | tr -d '[:space:]')" ]; then
            delete_processed_changelog_files
            normalize_changelog_spacing
            echo "No new local changelog entries for version $VERSION"
            return
        fi

        insert_new_splunk_entries_into_prepared_release "$VERSION" "$splunk_entries"
        delete_processed_changelog_files
        normalize_changelog_spacing
        echo "Added new local changelog entries for version $VERSION"
        return
    fi

    # Keep local notes already rendered into an unprepared section before adding new ones.
    if [ "$section_exists" -eq 1 ]; then
        local existing_splunk_entries
        existing_splunk_entries=$(extract_existing_splunk_entries "$existing_section")
        if [ -n "$existing_splunk_entries" ]; then
            existing_splunk_entries=$(format_github_pr_issue_links "$existing_splunk_entries" "https://github.com/signalfx/splunk-otel-collector")
            splunk_entries=$(merge_local_entries_by_category "$existing_splunk_entries" "$splunk_entries")
        fi
    fi

    local core_entries
    core_entries=$(fetch_and_format_upstream_changelog_entries "https://github.com/open-telemetry/opentelemetry-collector" "Core" "$VERSION")
    local contrib_entries
    contrib_entries=$(fetch_and_format_upstream_changelog_entries "https://github.com/open-telemetry/opentelemetry-collector-contrib" "Contrib" "$VERSION")
    local merged_content
    merged_content=$(merge_entries_by_category "$splunk_entries" "$core_entries" "$contrib_entries")

    # Assemble the complete release section.
    local replacement_content="This Splunk OpenTelemetry Collector release includes changes from the [opentelemetry-collector $VERSION](https://github.com/open-telemetry/opentelemetry-collector/releases/tag/$VERSION)
and the [opentelemetry-collector-contrib $VERSION](https://github.com/open-telemetry/opentelemetry-collector-contrib/releases/tag/$VERSION) releases where appropriate.

$merged_content"

    # Replace the version section with the complete content
    local new_changelog
    new_changelog=$(replace_version_section "$current_changelog" "$VERSION" "$replacement_content")
    echo "$new_changelog" > "$CHANGELOG_FILE"

    if [ "$section_exists" -eq 1 ]; then
        delete_processed_changelog_files
    fi
    normalize_changelog_spacing

    rm -rf "$TEMP_DIR"
    echo "Changelog preparation completed for version $VERSION"
    echo "Please review $CHANGELOG_FILE and remove unwanted entries before committing"
}

# Remove the temporary workspace on exit.
trap 'rm -rf "$TEMP_DIR"' EXIT

prepare_release_changelog "$@"
