# Flags and config

Read this page when you want to steer a [`/sdlc:research`](../research.md) run: pick the depth or the answer form, give background, or change how many workers run at the same time.

## Example

```text
/sdlc:research --topic "queue choice" --depth deep --format comparison --context "docs/queue notes.md" Which queue library fits 10k jobs a minute?
```

The run reads the first 64 KiB of `docs/queue notes.md` as background, starts one worker for each sub-question, and writes the answer as a comparison table.

## Flags

| Flag | Default | Values |
|---|---|---|
| `[question]` or `--question` | none | The question text. Give it once, not in both forms. |
| `--topic` | 3 to 6 words from the question | Short topic text of 1 to 50 characters, with at least one letter or digit. With no question, the run continues the newest file of the topic. |
| `--depth` | the skill picks | `quick`, `standard` or `deep`. The worker cap wins over the depth. |
| `--format` | the skill picks | `brief`, `comparison` or `report`. Independent of `--depth`. |
| `--context` | none | Path of a regular file with background. Quote a path with spaces. |
| `--caller` | `user` | `preplan:<topic>` or `plan:<run id>`. Set only by a calling skill. |

### Flags on a continued file

`--context`, `--depth` and `--format` take effect only when the run writes the question and the sub-questions: a new file, a new question on an existing file, or a file that stopped before its sub-questions were written.

| Route | `--context` | `--depth`, `--format` |
|---|---|---|
| The run writes the question | The skill reads the first 64 KiB as data | The flag wins and is written into the file |
| The file goes on at a later step | Not read. A run that you start prints `Research: --context not used, the file continues at step <n>.` | Not used. The file keeps its stored value. A run that you start prints `Research: --depth or --format not used, the file continues at step <n>.` |

## Config

| Key | Range | Default | File |
|---|---|---|---|
| `research.maxParallelWorkers` | 1 to 8 | 4 | `.sdlc-v2/local.toml` |

The key is the most workers that run at the same time. Rows above the cap run in waves.

- The file `~/.sdlc/local.toml` can set it too, and the project file wins. `$SDLC_USER_CONFIG` names another path for the user file.
- Set the key by hand. `/sdlc:setup` and the Setup tab of the dashboard do not offer a research section.
- A value that is not a whole number from 1 to 8 stops the run before it creates or changes a file. The run prints one `Research error:` line that names the key and the range 1 to 8. Fix the value and run the command again. The run never falls back to 4.
- A local file that cannot be read or parsed stops the run the same way, with a `Research error:` line that says the local config could not be read.
