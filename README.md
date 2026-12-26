# wsget

[![Tests](https://github.com/ksysoev/wsget/actions/workflows/main.yml/badge.svg)](https://github.com/ksysoev/wsget/actions/workflows/main.yml)
[![codecov](https://codecov.io/gh/ksysoev/wsget/graph/badge.svg?token=JKPRCA5SSV)](https://codecov.io/gh/ksysoev/wsget)
[![Go Report Card](https://goreportcard.com/badge/github.com/ksysoev/wsget)](https://goreportcard.com/report/github.com/ksysoev/wsget)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](https://opensource.org/licenses/MIT)

wsget is a command-line tool for interacting with a WebSocket server. It supports plain text and JSON messages and can save the output of the session into a file.

## Installation

### Downloading binaries:

Compiled executables can be downloaded from [here](https://github.com/ksysoev/wsget/releases).

### Install from source code:

```
go install github.com/ksysoev/wsget/cmd/wsget@latest
```

### Install with homebrew:

```
brew tap ksysoev/wsget
brew install wsget
```

## Usage

To use wsget, you need to specify the WebSocket URL:

```
wsget wss://ws.postman-echo.com/raw
```


You also can pass the initial request as part command line argument by using flag -r

```
wsget wss://ws.postman-echo.com/raw -r "Hello world!"
```


By default, wsget will print the data received from the WebSocket server only to the console. You can also save the data to a file using the -o flag:

```
wsget wss://ws.postman-echo.com/raw  -o output.txt
```

An existing file is overwritten once the connection is established. If wsget fails to connect, the file keeps its content.

The exception is a file that stdout or stderr is redirected to as well, for example with `-o /dev/stdout >> log` or `-o log >> log`. wsget does not empty it and writes the saved data through that stream, so the file holds everything in the order it was written, after any content it had before.

Headers for the handshake request are given with the -H flag:

```
wsget wss://example.com -H "X-Api-Key: my-key"
```

If the server redirects the handshake to another host or port, or from `wss` to `ws`, wsget follows the redirect without these headers, because they can hold secrets. Only `Referer`, `User-Agent` and `Origin` are still sent. A warning on stderr names the headers that were left out. If the final server needs them, connect to its URL directly. A redirect from `ws` to `wss` on the default ports of the same host keeps all headers.

### Control characters

A message can hold control characters that act on a terminal, for example to clear the screen or to change the color of the text. On a terminal, wsget shows them as visible escapes, such as `\u001b`, so they have no effect. This covers messages, the reason the server gives for closing the connection, the output of `-v`, the `Invalid command` and `Invalid binary request` messages of a session, and the error printed when wsget fails, for example when `wsget download` does. Newlines and tabs stay as they are.

The editors do the same with the text you edit, for example when a macro from someone else opens it with `edit`, and so does the query line of the fuzzy search. Only the display changes: an escape counts as one character for the cursor and for deleting, and the request is sent with the original characters.

When the output goes to a pipe or a file, plain text stays exactly as the server sent it, and errors and the messages about invalid input are not escaped either. In JSON messages the characters U+007F to U+009F are escaped there too, which does not change the meaning. This does not apply to the file written with `-o`, where all these characters stay as they are. Only when `-o` writes to a terminal, for example with `-o /dev/tty`, are they shown as visible escapes there too.

## CI / Headless Usage

wsget automatically detects when it is running without a terminal (e.g. GitHub Actions, Docker, scripts) and disables interactive keyboard input. No extra flags are needed — the following patterns work out of the box in headless environments:

**Send a request and wait for one response, then exit:**
```
wsget wss://example.com -r '{"hello":"world"}' -w 5
```
The first message received from the server counts as the response, whatever it is. If the server sends a message of its own before it replies (a greeting or a push right after the handshake), wsget prints that message and exits, and the reply to the request is never shown. This holds even when the server sent the message before the request went out. For such a server, use a script that takes the greeting first (see below).

**Run a YAML script** (make sure the script ends with `exit`):
```yaml
# script.yaml
- send {"my":"payload"}
- wait 10
- exit
```
```
wsget wss://example.com -i script.yaml
```

**Send a request to a server that sends a greeting first** — wait for the greeting, send the request, wait for the reply, then exit. Both messages are printed:
```yaml
# script.yaml
- wait 5
- send {"my":"payload"}
- wait 5
- exit
```
```
wsget wss://example.com -i script.yaml
```

**Listen only** — when keyboard input is off (stdin is not a terminal, or `--no-input` is given) and neither `-r` nor `-i` is set, wsget starts no request editor: it prints every incoming message until the server closes the connection or it is interrupted:
```
wsget wss://example.com --no-input | tee messages.log
```
Only messages go to stdout. When the server closes the connection normally, wsget writes `Connection closed by the server` to stderr; errors are written to stderr as `Error: ...`, once, and make wsget exit with code 1 (see [Exit codes](#exit-codes)).

In CI, where stdin is not a terminal, `--no-input` can be left out. In an interactive shell it is needed: piping only stdout keeps the keyboard on, so the request editor still starts.

**Force headless mode explicitly** (overrides the auto-detection):
```
wsget wss://example.com --no-input -i script.yaml
```

**Example GitHub Actions step:**
```yaml
- name: Test WebSocket server
  run: wsget wss://example.com -r '{"ping":1}' -w 5
```

### Exit codes

The exit code tells a script whether the session ended the way it was asked to:

| Code | How the session ended |
|------|-----------------------|
| `0` | It was interrupted (Ctrl+C, also while connecting or while a command runs, or a signal). |
| `0` | An `exit` command completed: the end of a script that ends with `exit`, or the reply to `-r ... -w N`. This holds whatever the connection does right after it. |
| `0` | The server closed the connection normally (close status 1000, or a close frame with no status) and no command given with `-r`, `-w` or `-i` was left unfinished. wsget writes `Connection closed by the server` to stderr. |
| `1` | Anything reported as `Error: ...` on stderr: a failed connect, a read error (for example a message bigger than `-s`), a close with any other status (including 1001) or a dropped connection, a command or a send that failed, a `wait` that timed out (`-w N` with no reply in time). |
| `1` | The server closed the connection normally before the commands given with `-r`, `-w` or `-i` finished, for example `-r ... -w 5` with a close instead of a reply. |
| `1` | Invalid flags or arguments, or a session that could not be set up (for example an invalid header or an unreadable history file). These are the only failures that also print the usage text. |

A session that fails after it was set up prints its error once and does not print the usage text.

wsget waits for a slow reader of its output (stdout or the file given with `-o`, such as a named pipe) as long as it takes. But an interruption (Ctrl+C or a signal) ends the session also while the reader takes nothing: output that is not written yet gets about 1 second in total, then wsget drops the rest. The last message can be cut in the middle. The exit code is still `0`, and stderr has one line that starts with `Warning: not all output was written`. If the reader takes everything in time, there is no warning.

Example:

```
wsget "wss://ws.derivws.com/websockets/v3?app_id=1" -r '{"time":1}'
Use Enter to input request and send it, Ctrl+C to exit
->
{
  "time": 1
}
<-
{
  "echo_req": {
    "time": 1
  },
  "msg_type": "time",
  "time": 1698555261
}
```

## Connection Mode Keyboard Shortcuts Documentation

| Key/Combination | Action |
| --- |---|
| **Esc** / **Ctrl + C** / **Ctrl + D** | Disconnect from the server. |
| **Enter** | Enter request editing mode. |
| **Ctrl + B** | Enter binary editor mode to compose and send a binary WebSocket message. Invalid base64 prints an error and the session goes on. |
| **Ctrl + L** | Clear the terminal and redisplay the welcome message. |
| **:** | Enter command mode to execute a specific command. An invalid command prints an error and the session goes on. |

**Ctrl + C** also stops a running command, such as `wait`, `sleep` or `ping`, and ends the session. The commands that follow it in a script, a macro or `repeat` do not run. Other keys do not interrupt a command: they take effect after it.

Messages that arrive while `ping` waits for its pong are printed after it. If the session ends first, for whatever reason, wsget prints them before it exits.

If the machine has no terminfo entry for your terminal, for example in a container, wsget prints a warning and uses the keys of xterm. Special keys, such as the arrows, may then not work in some terminals.


## Request/Command Editor Mode Keyboard Shortcuts

If the text takes more rows than the terminal has, the editor shows only the part around the cursor. Move the cursor to see the rest.

### General Navigation and Editing Shortcuts

| Key/Combination | Action |
| --- |---|
| **Left Arrow** | Move the cursor one position to the left. |
| **Right Arrow** | Move the cursor one position to the right. |
| **Space** | Insert a space character at the current cursor position. |
| **Enter** | Adds a newline or completes editing (depends on editor mode). |
| **Ctrl + J** | Add a line break at the cursor. It never sends the request, and does nothing in the command editor. |
| **Backspace** | Remove the character before the cursor. |
| **Delete** | Remove the character after the cursor. |

### Advanced Navigation

| Key/Combination | Action |
|---| --- |
| **Alt + Backspace** | Delete the word to the left of the cursor. |
| **Alt + Left Arrow** | Move the cursor to the start of the previous word. |
| **Alt + Right Arrow** | Move the cursor to the start of the next word. |
| **Alt + Delete** | Delete the word to the right of the cursor. |
| **Home** | Move the cursor to the start of the line. |
| **End** | Move the cursor to the end of the line. |

### Content Modification

| Key/Combination | Action |
| --- | --- |
| **Ctrl + U** | Clear all content from the editor. |
| **Ctrl + L** | Clear the terminal's display while retaining content and positioning. |

### History Navigation

| Key/Combination | Action |
| --- | --- |
| **Up Arrow** | Cycle to the previous request in history. |
| **Down Arrow** | Cycle to the next request in history. |
| **Ctrl + R** | Open interactive fuzzy search to find and select from history. It shows up to 10 matches, or fewer in a short terminal. Type more letters to reach the others. |
| **Tab** | Autocomplete current word from history. |

If the connection ends while you type a request or a binary request, wsget adds the unfinished text to the history before it exits. Press **Up Arrow** in the next session to get it back. An unfinished command is not saved, and neither is text that you leave with **Esc**, **Ctrl + C** or **Ctrl + D**, or when a signal stops wsget.

### Miscellaneous Shortcuts

| Key/Combination | Action |
|---| --- |
| **Ctrl + S** | Complete editing. |
| **Ctrl + C** or **Ctrl + D** or **Esc** | Interrupt the editing process; cancel and terminate editing. |

## Binary Editor Mode Keyboard Shortcuts

Binary editor mode is entered from connection mode with **Ctrl + B**. It allows composing and sending binary WebSocket messages. Input is expected as a standard base64-encoded string using the standard alphabet, including padding (`=`) when required, and without whitespace or newlines. The same navigation and editing shortcuts from the request editor apply. Mode-specific shortcuts are listed below.

| Key/Combination | Action |
| --- | --- |
| **Ctrl + S** | Complete editing and send the binary message. |
| **Ctrl + C** or **Ctrl + D** or **Esc** | Cancel and exit binary editor mode. |

## Macros

`wsget` provides a possibility for customization. You can create your sets of macros with a configuration file. the file should be located at `~/.wsget/macro/your_configuration.yaml`. `wsget` will read all files from this directory and use only configuration files that match the WebSocket connection hostname. A domain matches the host with that name and its subdomains: `example.com` is used for `example.com` and `api.example.com`, but not for `notexample.com`. Upper and lower case letters in host names are treated as the same.

```yaml
version: "1"
domains:
    - example.com
macro:
    ping:
        - |-
          send {
              "ping": 1,
          }
        - wait 5
```

Two files that match the same hostname cannot define a macro with the same name: `wsget` then refuses to connect. For this reason `wsget download` does not save a file that would add such a conflict. To update a downloaded file, download it again with the same file name.

`wsget download` refuses a redirect from an `https` URL to an `http` one and saves nothing, because others on the network could read or replace the file. To download over plain `http` anyway, pass the `http` URL itself.

### Primitive commands

- `edit {"ping": 1}` opens request editor with provided text
- `send {"ping": 1}` sends requests to WebSocket connection
- `wait 5` waits for responses or provided time out, whatever comes first. If the timeout is reached then an error will be returned. if `0` is provided command will wait response without a time limit. It takes the next incoming message, whenever it arrived: a message the server sent before the preceding `send` (for example a greeting) counts as the response
- `exit` interrupts the program execution
- `repeat 5 send {"ping": 1}` repeat provided command or macro defined number of times
- `sleep 1` sleeps for the provided number of seconds

### Macros arguments

Macro support [Go template language](https://pkg.go.dev/text/template). It provides a possibility to pass arguments to your macro command and substitute or adjust the behavior of your macro commands.

```
version: "1"
domains:
    - example.com
macro:
    authorize:
        - |-
          send {
              "authorize": "{{index .Args 0}}",
          }
        - wait 2
```

## License

wsget is licensed under the MIT License. See the LICENSE file for more information.
