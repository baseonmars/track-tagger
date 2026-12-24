# Track Tagger

Review and tag live-concert FLAC recordings using local notes and artwork. Track Tagger runs locally as a single executable with an embedded web interface.

## Start with a preview

```sh
go build -o track-tagger ./cmd/track-tagger
./track-tagger scan /music/concerts
./track-tagger scan /music/concerts --json --plan /tmp/concert-plan.json
./track-tagger serve /music/concerts
```

Open http://127.0.0.1:8787. Review source notes, metadata, file-to-title mappings, and artwork. Check the approval box after reviewing your changes, then choose **Save review** or, in write/copy mode, **Save and apply**. An unchanged saved review can be applied with **Apply saved review** without checking approval again. Editing any field requires approval again; restoring all fields to their saved values restores the saved-review action. Saving in write/copy mode also allows the watcher to apply approved corrections after the quiet interval. When files have changed recently, **Review available** in Preview and **Waiting to apply** in Write or Copy mean you can open the recording and save a review now. Applying changes waits for the quiet interval. For **Waiting for files**, check that copying or syncing has finished and all files are available offline. Recordings without show notes appear as **Completed** and stay untouched, including in Copy mode. Add show notes to have the watcher check the recording again, or enter and approve tags manually. Completed recordings need an approved change to apply again. If applying fails after saving, the review remains saved: reopen the recording, address the reported problem, and retry **Apply saved review**. The default server runs in preview mode and saves review decisions in application storage. Select `--write` or `--copy DEST` to apply metadata changes.

The running browser interface has an illustrated **Help** manual covering the full review, copy, undo, and recovery workflow. It is embedded with its screenshots for offline reading; the Windows desktop app also opens a local copy when processing is stopped. The [manual source](internal/manual/manual.html) is maintained in this repository.

## macOS desktop app

On macOS 13 or later, extract the release archive for your Mac (`darwin-arm64` for Apple silicon or `darwin-amd64` for Intel). Open **Track Tagger.app** from Finder. The archive also includes the `track-tagger` command-line executable. The app bundle uses an ad-hoc signature. If macOS blocks the first launch, verify the GitHub release download against its `SHA256SUMS` before following [Apple's instructions for opening a trusted app](https://support.apple.com/en-us/102445).

In **Session**, choose a music folder and keep **Preview** selected to review tags without changing media. Choose **Write** to tag files in place or **Copy** to show the separate destination field. Use the Start button for the selected mode to begin and open the review page in your default browser. In **Settings**, set preferences for discovery, review, and file changes before starting. Closing the browser leaves processing active. Click **Open review** to return to the running instance or **Stop** to stop processing with the launcher open. Closing the launcher window or choosing **Quit Track Tagger** waits for active work to finish and closes the app.

The app remembers the selected folders and mode and always opens stopped. The launcher and command line share review decisions, job history, and undo metadata in `~/Library/Application Support/track-tagger`.

To build and launch from the repository on a Mac with Go and the Xcode Command Line Tools installed:

```sh
./packaging/macos/build.sh
open "dist/Track Tagger.app"
```

<details>
<summary>macOS launcher screenshots</summary>

![Track Tagger on macOS with the Session tab and Preview selected](docs/images/mac-preview.png)

![Track Tagger on macOS with Copy selected and the destination field visible](docs/images/mac-copy.png)

![Track Tagger on macOS with the Settings tab open](docs/images/mac-settings.png)

</details>

## Windows desktop app

Download the Windows x64 installer for Windows 10/11 x64, or the ARM64 installer for Windows 11 ARM64. Each installer includes the desktop app and `track-tagger.exe` command line tool. The standalone Windows ZIPs include both executables. Installers are per-user and place the application in `%LOCALAPPDATA%\Programs\Track Tagger`; they do not require administrator access. Windows may show a warning when installing an unsigned release. Continue only if you obtained the installer from this project's GitHub Release; check that release's notes and signature status before installing.

- [Windows x64 installer](https://github.com/baseonmars/track-tagger/releases/latest/download/track-tagger-windows-x64-setup.exe)
- [Windows ARM64 installer](https://github.com/baseonmars/track-tagger/releases/latest/download/track-tagger-windows-arm64-setup.exe)

In **Session**, choose a music folder and mode. **Preview** is selected on first launch. Choose **Copy to another folder** to show the destination field, or **Update originals** to apply tags in place. Ordinary launches start stopped. Use the Start button for the selected mode to start processing and open the review page in your browser. In **Settings**, you can configure discovery, review, file changes, updates, and what happens when the launcher closes. **When window closes** defaults to **Keep running in the system tray**. Choose **Quit Track Tagger** to stop the watcher and exit when you close the launcher. The choice is saved immediately. Use the tray menu’s **Stop** to stop processing while leaving the app open, or **Quit** to close it. Closing the browser leaves the watcher running.

Select **Keep browser closed on start** in **Settings** to start processing in the background. **Session** shows the current checks and work that needs attention, including reviews, saved changes that need **Apply saved review**, failures, and recovery. If Windows allows notifications, opted-in sessions can show a tray notification for new work that needs attention. Select the notification to return to **Session**, then choose **Open browser** to review it.

The app checks GitHub for the latest stable release at startup when **Check automatically at startup** is enabled (default). You can also use **Check for updates** in **Settings**. The check retrieves public release information without sending music paths, audio, or review data. Turn off the startup check for fully offline use.

The **Updates** section of **Settings** shows whether the running copy matches the registered Windows installation. For an installed copy, **Install update** asks for confirmation, downloads and verifies the matching installer, and safely stops active work. The new native launcher reopens visibly. If processing was running when it stopped for the update, the launcher resumes it with the saved mode, folders, and polling setting. Use **Open browser** to return to the review page. If processing was stopped or the installation failed, the launcher reopens stopped. A failed resume shows an error in the launcher so you can correct settings and start again from **Session**.

If **Settings** shows **Portable or unregistered copy** or **Installation verification failed**, quit Track Tagger and open it from the Windows Start menu to retry with the installed copy. Use **Release notes** to download an update manually for portable copies and development builds. Windows may show a warning when installing an unsigned release.

Network shares can use polling instead of filesystem notifications; choose the polling option in the desktop app and allow the watcher to observe changes at its configured interval. After an interrupted write, start the app with the same state directory: recovery runs when a write operation resumes. Keep temporary files in place and check **History & undo** for the folders and mode needed to resume the recording.

The application stores configuration and history under `%APPDATA%\track-tagger`. Keep that data to retain review decisions, job history, and original metadata for undo. Upgrading replaces application files and retains this data. To uninstall, stop and quit Track Tagger first, then use Windows **Installed apps**. Uninstall removes the application but keeps configuration and history.

See the [Windows guide](docs/windows.md) for the full install, operating, recovery, and uninstall steps.

```sh
track-tagger scan SOURCE --dry-run
track-tagger scan SOURCE --write
track-tagger scan SOURCE --copy DEST
track-tagger apply /tmp/concert-plan.json        # preview only
track-tagger apply /tmp/concert-plan.json --write
track-tagger watch SOURCE --write
track-tagger serve SOURCE --copy DEST
track-tagger undo JOB_ID                        # preview restoration
track-tagger undo JOB_ID --write
```

`SOURCE` is a recording folder or a collection of folders. `--dry-run`, `--write`, and `--copy DEST` are mutually exclusive for every processing command. Each command requires an explicit `--write` or `--copy DEST` flag to apply changes. Flags work before or after the source argument. A scan reports blocked recordings and processes only ready recordings; inspect the preview/review queue for exceptions.

Use `--state DIR` to select application storage (default: your OS user configuration directory, `track-tagger` subdirectory). Storage must be outside both music trees. Keep this directory: it contains SQLite history, original metadata, copy ownership, and manual decisions. Plans must also be saved outside music trees. A fresh dry-run scan leaves application storage uncreated; an existing store may be opened to read saved decisions.

## Suggestions from show notes

In the desktop launcher, select **Offer suggestions from show notes** in **Settings** before starting. On the command line, run `track-tagger serve SOURCE --note-suggestions PATH`, pointing to the bundled `note-suggestions/bert-agreement.bin.gz`. On macOS the pack is inside `Track Tagger.app/Contents/Resources/note-suggestions/`. In the container image, pass `--note-suggestions /note-suggestions/bert-agreement.bin.gz` to `serve`.

Open a recording that needs review and choose **Check notes**. Where two local models agree, the page highlights the original words and shows the proposed field value. **Use in draft** updates the editable form. For a venue or city, check the proposed album name. If you have entered a custom album, you can copy the suggestion into it yourself. Save the edit through the usual review approval. Suggestions are optional and run offline.

## Listen while reviewing

Open a recording and press **Play** beside a track. One shared player provides play/pause, seeking, volume, and previous/next controls. Audio loads when you press Play. Use the previous/next controls to select another track. Files stream locally with HTTP range support and remain unchanged by playback.

FLAC, ordinary PCM WAV, MP3, and Ogg audio (`.ogg`, `.oga`, `.opus`) are available for browser playback, subject to the browser's codec support. A recording containing any non-FLAC audio is **playback-only**, including mixed-format folders; metadata editing and writing remain restricted to FLAC-only recordings. Playback is restricted to locally available files in the current recording collection. Refresh the page if a track changed after loading it.

## Discovery and review

**Rename FLAC files** defaults on. The Windows and macOS launchers save this preference for your user account across music folders and CLI sessions. Change it before starting the service, or pass `--rename-files=false` or `--rename-files=true` to `scan`, `serve`, or `watch` for one invocation. Preview shows proposed names. Write mode renames eligible originals in place; Copy mode gives the destination copies the proposed names. A saved plan retains its filename choice when applied.

With **Rename FLAC files** enabled, set **Filename format** in launcher or browser **Settings**. Both launchers save a valid edited format when you start processing. To keep a change without starting processing, click **Save format** before quitting. The default is `%n %t.%e` (`01 Morning Dew.flac`). Use `%n` for automatic numbering, `%D` for a disc ID (`d1t01`), or `%s` for a set ID (`s1t01`), with one number token. Use `%t` for title, `%a` for album, `%d` for concert date, and `%%` for a literal percent sign. End with `.%e`. For example, `%d - %n %t.%e` can produce `1977-05-08 - t01 Morning Dew.flac` when the date is known. Use `%n` when filenames number tracks continuously across sets. Saved reviews and plans keep their original format.

For recordings whose notes list separate **Early Show** and **Late Show** tracklists, use `%S %t.%e` to produce names such as `Early Show 01 Morning Dew.flac`. If a show has multiple sets, the name includes the set, such as `Late Show Set 2 01 Morning Dew.flac`. Compact source names include `earlyt01.flac` for early show track 01 and `lates201.flac` for late show set 2 track 01. A compact set identifier uses one digit for the set and two for the track. The names can start with an artist abbreviation and a date, as in `db1987-12-15lates201.flac`, when the date agrees with the notes. Keep the printed track numbers and add an explicit number to any unnumbered song that has an audio file. Files that need manual mapping keep their names. Other formats keep the source names on these recordings to preserve their show identifiers. On ordinary recordings, `%S` uses automatic numbering.

For a single-disc recording, select **Omit disc tags for this recording** and approve the review to avoid a “1 of 1” display. Applying removes both `DISCNUMBER` and `DISCTOTAL` from included tracks, including existing values. Leave Disc at 1 for matching. This option doesn’t change filenames. To restore the numeric tags, clear the option and approve a new review.

In the review for a combined show or a single show with verified numbered sets, select **Use show or set labels for disc numbers and clear disc totals**. Confirm the proposed FLAC `DISCNUMBER` values, such as `early show`, `late show set 2`, or `set 1`, then approve the review. For a single show, the notes must list multiple numbered sets and the files must match that track list. Names such as `set 101.flac` and `s2t01.flac` identify each set and track. Continuous track numbers can also identify sets when the complete sequence matches the notes. Applying removes the `DISCTOTAL` tag from included tracks. The choice applies to that recording and is independent of filename format. Keep the numeric default for players that need numeric disc values for sorting or display. To restore the numeric disc number and total, clear the option and approve a new review.

For a default on new reviews, open **Settings → Disc labels**. The Windows launcher saves your selection immediately while processing is stopped. In the browser, also click **Save disc label default**. **Disc (numeric)** is the initial default. **Early/Late Show** selects labels on verified combined shows, including shows with nested sets. **Set** selects labels on verified sets within a single show. **Automatic** selects either type and carries over the previous enabled label preference.

A text label default sends new recordings with verified show or set labels to review. If the recording uses a different type of label, select its label option or approve numeric disc tags. Recordings without verified labels use numeric disc tags. The Settings choice is shared by editions using the same state directory, but each edition needs its own approval. Refresh any tabs opened before the setting changed. To update a saved or completed edition, reopen its review, set the label option as desired, and approve and apply the change in Write or Copy mode.

From a review, choose **Open another recording (new tab)** to open the library in a new tab and select another recording. This helps with sibling folders, such as 16-bit and 24-bit versions, under a shared source. Each recording has a separate review. Edit, save, and apply each one independently.

The `%t` filename token cleans trailing guest markers (`*`, `#`, and `@`, including combinations) and turns `/` between title words into `and`, so `tuning/banter` becomes `tuning and banter`. These cleanups affect filenames only. Tags and notes retain the original markers. With **Rename FLAC files** enabled, matching shntool tables and `.ffp` references are updated to the new filenames.

In filenames, `%t` replaces segue markers `>` and `->` with `}`. For example, `Opening -> Reprise >` becomes `01 Opening } Reprise }.flac`. A double slash in a title marks missing audio. For these tracks, `%t` removes the double slashes and adds `(incomplete)` once. For example, `//Opening` becomes `01 Opening (incomplete).flac` and `Re//prise` becomes `02 Reprise (incomplete).flac`. The show notes and FLAC title tag keep the original title. If this changes a previously approved filename, check the preview and save the review again.

Use **Rename FLAC files** in a recording’s track list to override the default for that recording. Names such as `01 Uncle John's Band.flac` use the track number and title. In flat folders with disc- or set-specific track numbers, automatic numbering includes the disc on every track, including `d1t01` for disc 1. Numbered disc or set subfolders supply the disc themselves. Track Tagger also uses explicit disc identifiers when a title contains a competing track identifier. When a track filename supplies the only evidence that resolves an ambiguous concert date, Track Tagger keeps that filename. Filename characters Windows cannot use become underscores. **Leave this file untouched** preserves an extra track’s name and tags. Save and apply a reviewed rename when its preview looks right. Conflicting destinations block a rename, including names that differ only by case or Unicode normalization. **Companion file changes** shows what will happen to checksums. After editing a title, choose **Refresh companion preview** to see the new plan.

- Recursive discovery groups explicit `Disc 1`, `CD2`, and `Set 1` folders with their parent recording. Other nested recording folders remain independent.
- UTF-8 and Windows-1252 notes support labelled artist/venue/city, concert dates, numbered tracks, written `Set One` through `Set Ten` headings, explicit sets/discs (including `Set I` and `Set II`), encore annotations, and indented segue continuations. Ambiguous continuations require review. Technical sections resume track parsing only after an explicit track-list, set, or `dNtN` marker. Filename IDs include `t01`, `s1t01`, `d1t01`, `1-01`, date-prefixed `s1t01`/`t01`, compact set names such as `set 201.flac` (set 2, track 1), and leading numbers. A valid dated identifier can be followed by a space and a description, as in `Band1998-08-15t01 Song.flac`. For `Band198x-xx-xxt01.flac`, Track Tagger reads track 1 and leaves the concert date for review if the notes lack a date. Track titles come from show notes and are matched by identifier. When notes number tracks continuously across sets and files in the same folder use identifiers that restart at 1 for each set, Track Tagger matches a set only when its files cover every expected track number exactly once. Review any sets with missing, extra, or duplicate file numbers.
- For a single show, a filename such as `silverfincht01.flac` identifies track 1 when the notes name Silver Finch as the artist. The prefix must match the full artist name after removing spaces, using letters only and ignoring case. The final `t` takes a positive two- or three-digit track number.
- When a recording has several text files, Track Tagger reads their metadata and compares the track lists they contain. Files without track entries leave the mapping to the files that list tracks. Copies of the same ordered list count once. Competing lists with overlapping track identifiers require review.
- Track titles omit trailing duration annotations such as `(5:22)` and `[1:05:22]`, and duration columns separated by a tab or multiple spaces. A time within a title, such as `Meet Me at 5:00`, stays in the title.
- See the [notes parser corpus and evaluation](docs/research/notes-parser-evaluation.md) for the frozen synthetic corpus, source methodology, baseline comparison and reproduction steps.
- Structured artist/date/city `@` venue, artist/venue/city/date, artist/event/venue/city/date, and two-line `Artist - Date` / `Venue - City, Region` headers are recognized. The two-line form also accepts spaced en or em dashes. In five-line headers, the event and venue form the album venue (for example, `Isle of Wight Festival, East Afton Farm`). When no labelled or structured artist appears in the notes, the first nonempty line can suggest an artist. If any notes supply track entries or a concert date, Track Tagger draws suggestions from those files. Conflicting suggestions leave the artist empty. Confirm the artist against the source notes before applying. Track lists may use punctuation or whitespace after their numbers; technical duration reports are excluded.
- An ambiguous numeric date such as `03/04/1970` uses a valid `YYYY-MM-DD` date in the recording folder name, notes filenames, or audio filenames when it selects exactly one interpretation. When either order remains possible, **Use US format for ambiguous dates** defaults on and reads this as March 4. Turn it off in either desktop launcher or use `--us-dates=false` on the CLI to require review of the month-first proposal. The browser’s **Settings → Concert dates** changes the choice for the running service. Conflicting filename dates also require review; check the proposed date against the notes before approving it. Ancestor folders do not count, and filenames never supply a date absent from concert notes. The preference selects the month and day for four-digit years. A two-digit year alone cannot establish the century. Invalid dates and multiple distinct concert dates leave the date empty. Date-only lines immediately before later track sections also count as concert dates; `01/xx/1968` retains January 1968 without inventing a day. Recording Info and Transfer Info sections, transfer dates, technical sections, and trailing production dates are excluded from concert metadata.
- Missing files, missing titles, duplicate numbering, conflicting dates/performers/tags, and ambiguous artwork enter the review queue. Checksum manifests are checked for referenced file presence.
- Default album: `YYYY-MM-DD - Venue, City`. Concert date becomes `DATE`. Explicit sets become discs. For bonus tracks by another performer, use the optional per-track artist field; the album artist stays unchanged. Existing populated tags/artwork are preserved unless a review explicitly approves replacement.
- Concert dates accept `YYYY`, `YYYY-MM`, or `YYYY-MM-DD`. In review, you can also enter a decade (`198x-xx-xx`), year (`1985-xx-xx`) or month (`1985-04-xx`) with placeholders. When the date field is blank, a single standalone placeholder from the notes can appear as a suggestion. Uncheck **Date unknown** before entering or selecting a date. Track Tagger keeps the exact text in the `DATE` tag and the `%d` filename field. To preserve existing date tags, clear the date and select **Date unknown**. The Google lookup opens only when clicked and searches artist and album, falling back to the recording folder name when both are missing.
- Review decisions retain input hashes. Relevant input changes invalidate those decisions; stale browser forms and saved plans are rejected. Edited JSON plans must explicitly set `Reviewed` to `true` and still pass file/mapping/evidence validation.

The quiet interval defaults to two minutes. Recently modified recordings awaiting work show **Waiting for files** until their inputs settle. A recording that still matches its recorded completion can show **Completed** immediately after validation. Watchers measure time since observed changes, add recursive directory watches, and reconcile every five minutes. Use `--poll` for network shares (15-second observations). Watcher failures fall back to polling and are logged. Use `--settle 0s` for deliberate testing on disposable copies.

After folder discovery, the web library shows recordings while validating them one at a time in the background. Open a recording to prioritize it after the current recording finishes. Progress and library entries update automatically; an open review keeps its edits and playback and asks you to refresh when newer details are available. Saving and applying become available once that recording is validated, even while others are still loading. A failed recording does not prevent the remaining recordings from loading. Refresh the page to retry a discovery error.

The default Compact layout shows the Recordings library in 32-pixel rows, with 100 recordings per page. Search, filter by status, and use sortable columns to find a recording. The review page puts Album and Notes tabs in a sidebar beside a dense track table. In **Settings**, choose **Compact** or **Classic**; Classic preserves the card library and full-width review layout. The layout choice is saved only in this browser. Recordings without a known modification time sort last. After saving a review or applying tags, the page returns to Recordings so you can choose the next item.

The show-notes signature is off by default. In **Settings**, enable **Add ‘Tagged with Track Tagger’ to show notes** to append that line automatically when tagging a recording with a single eligible show-notes file. Preview shows the file and the line to append. When multiple notes files need a choice, select the file in the recording’s review. To skip the signature for a recording, clear the signature checkbox and save the review. The watcher uses the saved choice. Copy mode adds the line to the destination notes, and undo restores the prior notes alongside the tags.

The Recordings page shows audio file counts as soon as folder discovery finishes. You can open a recording to prioritize its checks. The watcher waits for the current scan to finish before applying automatic changes or starting a follow-up scan. File changes during a scan trigger a refresh before automatic processing resumes.

The watcher and browser share background validation. The state database can reuse audio hashes for recordings awaiting review across restarts when file paths, identities, sizes, modification times and change times still match. Track Tagger still reads the notes and FLAC headers. After an upgrade or apply, the first background validation that confirms a recording is completed can save its preview in the state database. Later observations, including after restart, can reuse the completed preview without reading file contents when the source file set, identities, sizes, modification and change times, and relevant review and settings state still match. Completion previews are specific to the running mode and destination. In Copy mode the destination files must still match too. Changes or unavailable file identity trigger regular validation.

Background validation pauses for review saves and media operations while library pages and progress stay available. Saving or applying refreshes the affected recording. Review saves, applies, undo, and CLI scans use fresh content checks.

Recognized partial-download extensions, zero-length files, macOS dataless files, and Windows offline/recall attributes wait for local availability. Pin cloud recordings locally before processing, especially on Linux and network shares where placeholder attributes vary by provider.

## Write and recovery guarantees

Copy mode mirrors paths relative to `SOURCE`, including each recording's accompanying files. It rejects overlapping trees and symlinks, creates independent files, refuses unrelated destination collisions, and updates application-owned outputs only while their recorded hashes match. Sources stay byte-identical. Replacing an existing copy with different audio is refused; select a new destination for changed audio. Collection-level files outside discovered recordings are not copied.

FLAC processing streams audio. The adapter bounds metadata lengths, preserves unknown blocks and unrelated comments, and verifies SHA-256 identity of the exact audio payload. It stages beside the destination, syncs, rechecks source/evidence and destination hashes, and replaces through a platform adapter. A SQLite journal records intent before each replacement and recovers interrupted file commits on the next write command. A process lock serializes writers using the same state directory.

Saving and applying a selected recording do not read unrelated recordings' payloads. Applying still freshly checks the entire selected recording before each file replacement, as well as the source and destination files. Large recordings with many tracks therefore retain repeated full-recording reads during a write; background preview evidence never replaces these integrity checks.

Track Tagger stages the changes for one recording together, including companion files, even when filenames stay the same. Allow space for the staged files alongside the originals. Track Tagger verifies the staged files and records a recovery plan before moving any originals. Files move one at a time, so other programs may see a partial update until the job finishes. If a file changes unexpectedly, recovery stops for inspection. Jobs from older versions may still need individual files to be retried.

Original metadata stays in history. Undo restores metadata in either mode, restores original filenames in Write mode, and refuses subsequent external edits or later tagging jobs. Undo of a fingerprint creation removes the unchanged generated file. Undo of a replacement restores the previous manifest. Undo pauses automatic tagging of that recording until it is reviewed again.

Track Tagger verifies audio identity during processing. Use a FLAC decoder to check frame CRCs and an independent source to verify download completeness. Keep an independent backup of important collections. Metadata edits change whole-file MD5 checksums, and filename changes can invalidate references in checksum manifests.

**Automatically update verified checksums** defaults on. When Track Tagger edits tags or renames tracks, it updates affected entries in supported whole-file MD5 manifests and preserves unaffected entries. If an existing MD5 is stale, Track Tagger can refresh it after verifying the decoded audio against an independent FLAC fingerprint. That verification supports 4- to 24-bit FLAC with a known sample count. Unverified or ambiguous changes require review.

**Automatically create or rebuild `.ffp` files** defaults on for new and upgraded installations. For eligible recordings, Track Tagger creates `<recording folder name>.ffp` from the accepted FLACs and their final filenames. A current fingerprint file stays byte-for-byte intact. If only the filenames change, Track Tagger updates the verified references and preserves the file’s formatting and comments. It rebuilds a single incomplete manifest after verifying the audio and existing entries. Fingerprint mismatches, unexplained entries, and competing manifests require review. Check the track list and the proposed changes before accepting the review. If a revised source supplies a different fingerprint file for an existing Copy, review which destination manifest will be retained and which previously owned file will be removed. Browse and scan flag current fingerprints for review if the FLAC headers report an unsupported bit depth or an unknown sample count. Automatic fingerprint verification supports 4- to 24-bit FLAC with a known sample count. Explicit companion checks, review saves and apply verify matching fingerprints against decoded audio. If verification fails, keep the original and locate a verified source in a supported FLAC format before continuing with automatic fingerprint maintenance.

The two checksum preferences are independent. With automatic `.ffp` maintenance off, standalone fingerprints follow the existing verified rename rules. Track Tagger can also update verified filename references embedded in `.txt` or `.nfo` show notes. With **Rename FLAC files** enabled, Track Tagger updates filenames in existing shntool length tables such as `shntool_len.txt`. It keeps the measured values and matches each row by filename or a unique disc and track identifier. An extra, missing or ambiguous row requires review.

In **Companion file changes**, expand **Preview updated report entries** to check the proposed filenames. Existing shntool tables in the show notes use the corresponding standalone measurements when available. Embedded FLAC fingerprints must agree with the verified tracks. Track Tagger preserves the surrounding prose and stages the reports, notes and tracks together. If a completed recording has outdated report entries, review and approve the proposed repair before applying it.

If a fingerprint blocks a rename, check the reported companion file, line, and track. Compare the FLAC and fingerprint list with a verified copy of the same edition, including bit depth and sample rate. Verify the FLAC directly without converting it to WAV.

**Companion file changes** lists the planned **Create**, **Update filenames**, or **Rebuild** action and its target. Preview leaves files unchanged. Write updates the recording folder and Copy writes the destination. The next authorized Write or Copy scan can fill in a missing `.ffp` for a previously completed, otherwise eligible recording without retagging it. Plans and reviews saved before this feature keep their original checksum actions. To include a rebuild, preview the new companion changes and save a fresh review.

Preview shows the companion changes. Write mode updates the source manifest in place, and Copy mode updates the destination copy. Track Tagger records these changes for recovery and undo.

Change the preference in the Windows or macOS launcher before starting. The preference applies across music folders and CLI sessions. Use `--update-checksums=true|false` and `--auto-ffp=true|false` with `scan`, `serve`, `watch`, or `apply` to override either preference for one command.

When automatic checksum updates are off, **Clean up whole-file MD5 manifests** defaults on for new reviews. Saved reviews keep their previous choice. To remove an eligible manifest, enable cleanup and choose where to record the removal in the show notes. The preview and removal entry identify existing mismatches. Copy mode retains an existing destination manifest when a checksum that differs from the source still matches a destination FLAC. If a companion file blocks a rename, the review explains why. Clear **Rename FLAC files** to keep the original filenames.

### Temporary files after a write

During an update, Track Tagger moves each original it replaces to a temporary name beginning with `.track-tagger-rename-backup-`. A backup can hold an entire FLAC track. Track Tagger checks the published files before removing the backups. If you see these files or `.track-tagger-rename-stage-*` after processing stops, leave them in their original folder. Close any player or editor using the files, then restart with the same source, write or copy mode, copy destination if applicable, and state directory so Track Tagger can finish recovery.

A pending job blocks new reviews for that recording until recovery finishes. Check the recording page or **History & undo** for the job ID and the settings needed to resume. If recovery fails again, check **Details** in the Windows launcher or the terminal running Track Tagger for the error.

Older Windows builds could leave `.track-tagger-removed-*` files after a write. They may contain a full original track or a removed companion file. After recovery succeeds, stop Track Tagger, verify the expected recording and companion files, and move any leftover `.track-tagger-removed-*` files out of the music tree before deciding whether to discard them. Keep unrecognized backup files until you know what created them.

## Web access and services

The server binds to localhost by default. Remote access requires both `--remote` and a token of at least 16 characters:

```sh
export TRACK_TAGGER_TOKEN='replace-with-a-long-random-secret'
track-tagger serve SOURCE --copy DEST --remote --addr 0.0.0.0:8787
```

Use any Basic Auth username and the token as password. Put remote access behind HTTPS or an encrypted private tunnel. CSRF, origin and localhost Host checks protect mutations. Tokens never appear in command arguments.

[Deployment examples](deploy/README.md) cover LaunchAgent, systemd, Windows Task Scheduler, Docker Compose, Proxmox Linux VMs, and compatible Synology containers. Examples use `--write`; follow the platform instructions to install and enable a watcher.

For Roon, inspect its metadata preferences for the album and prefer file metadata for fields you want Track Tagger to control, then rescan the watched storage location after a verified tagging run. Roon may retain its own identified metadata; tagging a file alone does not force every Roon display field to change.

## Development, tests, and releases

```sh
go test -race ./...            # unit, integration, and CLI/HTTP end-to-end tests
go vet ./...
node --test internal/webui/testdata/*.test.cjs  # development only; Node 24
go test ./internal/catalog -fuzz FuzzNotes -fuzztime 10s
go test ./internal/media -fuzz FuzzMetadata -fuzztime 10s
```

Fixtures cover Miles Davis's 10-title/9-file mismatch, Ringo Starr's 25-title/26-file mismatch, Ramblin' Jack's conflicting dates, Hendrix's unnumbered partial setlist, and failure/recovery cases. Fixtures include synthetic cases and text regressions shaped from local Snarky Puppy and Miles Davis notes.

GitHub Actions checks formatting, vet, and native race/unit/e2e tests on Linux, macOS, and Windows. Successful runs upload amd64/arm64 archives for all three platforms. On `main`, Conventional Commits determine release versions: `feat` creates a minor release, `fix` and `perf` create a patch release, and breaking changes create a major release. Documentation-only changes do not create a version. After tests, archives, and installers build, CI waits for approval in the protected GitHub `github-release` environment. It then pushes the matching container image, creates a draft, attaches all archives, Windows installers, and SHA-256 checksums, verifies the attachments, and publishes the release. The same approval gate applies to manual `v*` releases and manual GHCR publication. A merge does not by itself publish a release. Generated release tags do not trigger a second workflow; the main workflow builds and publishes the matching container image directly. Manual container workflow runs default to build-only. Windows release signing is configured through [Azure Artifact Signing and GitHub OIDC](docs/windows-signing.md); the first signed release still requires explicit release approval and CI acceptance. Existing published releases remain unsigned.

## License

Track Tagger is licensed under the [BSD 3-Clause License](LICENSE).
