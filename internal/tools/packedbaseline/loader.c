// Copyright Splunk, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//      http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

#include <errno.h>
#include <fcntl.h>
#include <lzma.h>
#include <mach-o/getsect.h>
#include <mach-o/ldsyms.h>
#include <signal.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

struct embedded_section {
    const uint8_t *data;
    size_t size;
};

static struct embedded_section section_data(const char *name)
{
    unsigned long size = 0;
    const uint8_t *data = getsectiondata(&_mh_execute_header, "__DATA_CONST", name, &size);
    return (struct embedded_section){data, size};
}

static int write_bytes(FILE *file, const uint8_t *data, size_t size)
{
    if (fwrite(data, 1, size, file) != size) {
        perror("writing restored collector");
        return -1;
    }
    return 0;
}

static int write_metadata(FILE *file, struct embedded_section compressed, uint64_t expected_size)
{
    lzma_stream stream = LZMA_STREAM_INIT;
    lzma_ret status = lzma_stream_decoder(&stream, 64 * 1024 * 1024, 0);
    uint8_t buffer[64 * 1024];
    stream.next_in = compressed.data;
    stream.avail_in = compressed.size;

    while (status == LZMA_OK) {
        stream.next_out = buffer;
        stream.avail_out = sizeof(buffer);
        status = lzma_code(&stream, LZMA_FINISH);
        if (stream.total_out > expected_size ||
            write_bytes(file, buffer, sizeof(buffer) - stream.avail_out) != 0) {
            break;
        }
    }
    int valid = status == LZMA_STREAM_END && stream.avail_in == 0 &&
        stream.total_out == expected_size && !ferror(file);
    lzma_end(&stream);
    if (!valid) {
        fprintf(stderr, "could not restore Go metadata (XZ status %d)\n", status);
        return -1;
    }
    return 0;
}

static int restore_collector(const char *path)
{
    struct embedded_section prefix = section_data("__baseline_head");
    struct embedded_section suffix = section_data("__baseline_tail");
    struct embedded_section metadata = section_data("__baseline_xz");
    struct embedded_section size = section_data("__baseline_size");
    uint64_t expected_size;
    if (!prefix.data || !suffix.data || !metadata.data || !size.data ||
        size.size != sizeof(expected_size)) {
        fprintf(stderr, "missing embedded collector sections\n");
        return -1;
    }
    memcpy(&expected_size, size.data, sizeof(expected_size));

    int fd = open(path, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0700);
    if (fd < 0) {
        perror("creating restored collector");
        return -1;
    }
    FILE *file = fdopen(fd, "wb");
    if (!file) {
        perror("opening restored collector");
        close(fd);
        return -1;
    }
    int result = write_bytes(file, prefix.data, prefix.size);
    if (result == 0) {
        result = write_metadata(file, metadata, expected_size);
    }
    if (result == 0) {
        result = write_bytes(file, suffix.data, suffix.size);
    }
    if (fclose(file) != 0) {
        perror("closing restored collector");
        return -1;
    }
    return result;
}

static int wait_for_collector(pid_t child, const sigset_t *signals)
{
    for (;;) {
        int status;
        pid_t result = waitpid(child, &status, WNOHANG);
        if (result == child) {
            return WIFEXITED(status) ? WEXITSTATUS(status) : 128 + WTERMSIG(status);
        }
        if (result < 0) {
            if (errno == EINTR) {
                continue;
            }
            perror("waiting for restored collector");
            return 1;
        }
        int signal_number;
        int err = sigwait(signals, &signal_number);
        if (err != 0) {
            if (err == EINTR) {
                continue;
            }
            fprintf(stderr, "waiting for signals: %s\n", strerror(err));
            return 1;
        }
        if (signal_number != SIGCHLD) {
            // Until waitpid reaps it, the PID still identifies our child.
            kill(child, signal_number);
        }
    }
}

static int start_collector(const char *path, char **argv, const sigset_t *signals,
    const sigset_t *child_mask)
{
    posix_spawnattr_t attributes;
    int err = posix_spawnattr_init(&attributes);
    if (err != 0) {
        fprintf(stderr, "initializing collector spawn: %s\n", strerror(err));
        return 1;
    }
    err = posix_spawnattr_setsigmask(&attributes, child_mask);
    if (err == 0) {
        err = posix_spawnattr_setflags(&attributes, POSIX_SPAWN_SETSIGMASK);
    }
    pid_t child;
    if (err == 0) {
        err = posix_spawn(&child, path, NULL, &attributes, argv, environ);
    }
    posix_spawnattr_destroy(&attributes);
    if (err != 0) {
        fprintf(stderr, "launching restored collector: %s\n", strerror(err));
        return 1;
    }
    return wait_for_collector(child, signals);
}

static void signal_pending(int signal_number)
{
    (void)signal_number;
}

int main(int argc, char **argv)
{
    (void)argc;
    // Block before restoring the file so a signal during startup is forwarded
    // after spawn. The collector starts with the caller's original signal mask.
    sigset_t signals;
    sigset_t child_mask;
    const int watched[] = {SIGHUP, SIGINT, SIGQUIT, SIGTERM, SIGCHLD};
    sigemptyset(&signals);
    for (size_t i = 0; i < sizeof(watched) / sizeof(watched[0]); i++) {
        sigaddset(&signals, watched[i]);
    }
    if (sigprocmask(SIG_BLOCK, &signals, &child_mask) != 0) {
        perror("blocking collector signals");
        return 1;
    }
    // Treat even inherited ignored signals as pending for sigwait. Spawn
    // resets caught signal dispositions for the new executable.
    struct sigaction action = {.sa_handler = signal_pending};
    sigemptyset(&action.sa_mask);
    for (size_t i = 0; i < sizeof(watched) / sizeof(watched[0]); i++) {
        if (sigaction(watched[i], &action, NULL) != 0) {
            perror("setting collector signal disposition");
            return 1;
        }
    }

    const char *tmp = getenv("TMPDIR");
    if (!tmp || !*tmp) {
        tmp = "/tmp";
    }
    char *directory;
    if (asprintf(&directory, "%s/otelcol-packed.XXXXXX", tmp) < 0) {
        perror("allocating temporary directory path");
        return 1;
    }
    if (!mkdtemp(directory)) {
        perror("creating private collector directory");
        free(directory);
        return 1;
    }

    char *path;
    int result = 1;
    if (asprintf(&path, "%s/otelcol", directory) < 0) {
        perror("allocating restored collector path");
    } else {
        if (restore_collector(path) == 0) {
            result = start_collector(path, argv, &signals, &child_mask);
        }
        if (unlink(path) != 0 && errno != ENOENT) {
            perror("removing restored collector");
        }
        free(path);
    }
    if (rmdir(directory) != 0) {
        perror("removing private collector directory");
    }
    free(directory);
    return result;
}
