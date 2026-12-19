# Windows guide

Track Tagger desktop builds support Windows 10/11 on x64 PCs and Windows 11 on ARM64 PCs. Choose the matching installer from the GitHub Release. The x64 installer is not offered on ARM64 Windows, where the native ARM64 build is available. A standalone ZIP for either architecture contains `track-tagger-gui.exe`, `track-tagger.exe`, the license, and this README.

Direct links to the latest stable installers:

- [Windows x64 installer](https://github.com/baseonmars/track-tagger/releases/latest/download/track-tagger-windows-x64-setup.exe)
- [Windows ARM64 installer](https://github.com/baseonmars/track-tagger/releases/latest/download/track-tagger-windows-arm64-setup.exe)

## Install and upgrade

The installer runs for the current Windows user and installs under `%LOCALAPPDATA%\Programs\Track Tagger`; it does not request administrator access. The Start menu shortcut opens the desktop app. Setup can also add a desktop shortcut and launch the app when it finishes. The CLI, `track-tagger.exe`, is installed in the same folder for use from PowerShell or Windows Terminal. If Track Tagger is running during an upgrade or uninstall, choose **Quit** from its notification-area menu, then retry. Setup and the uninstaller will not close the app or replace its files while it is running. Windows may show a warning when installing an unsigned release; use installers downloaded from this project's GitHub Releases and check the release's signature status. Future release signing setup is described in the [Windows signing guide](windows-signing.md).

An upgrade replaces program files while retaining your settings and application state. Those files are under `%APPDATA%\track-tagger`. They include saved folder/mode preferences, SQLite job history, original metadata, and review decisions. Back up this directory if you need to preserve history independently.

## Choose folders and mode

Launch **Track Tagger** from the Start menu. In **Session**, choose a music folder and select **Preview**, **Copy to another folder**, or **Update originals**. Preview is selected initially. Choosing Copy shows the destination field. The app saves folders, mode, and polling when you start or quit. Ordinary launches restore those choices and wait for you to start processing.

<details>
<summary>Windows Copy mode screenshot</summary>

![Track Tagger on Windows with Copy to another folder selected and the destination field visible](images/windows-copy.png)

</details>

Open **Help** in the desktop app for the illustrated offline manual, even when processing is stopped. The running browser interface has the same guide at **Help**, alongside Recordings and History & undo.

The app checks GitHub for the latest stable release at startup when **Check automatically at startup** is enabled (the default). In **Settings**, click **Check for updates** for an on-demand check. These checks retrieve public release information without sending music paths, audio, settings, or review data. Disable **Check automatically at startup** for fully offline use.

The **Updates** section shows the installation status even when you have the latest version. If an installed copy finds an update, click **Install update** and confirm to download the matching x64 or ARM64 installer and verify it against `SHA256SUMS`. Track Tagger safely stops active work and reopens the native launcher visibly after installation. If processing was running when it stopped for the update, it resumes with the saved mode, folders, and polling setting. Click **Open browser** to return to the review page. If processing was stopped or installation failed, it reopens stopped. If resume fails, read the launcher error, correct the settings, and start again from **Session**. If installation cannot start, the current app stays available so you can retry.

If you see **Portable or unregistered copy** or **Installation verification failed**, choose **Quit** in the launcher or the notification-area menu. Open **Track Tagger** from the Windows Start menu and check for updates again. Click **Release notes** to review each release or download a manual update for a portable copy or development build. You can also download a stable installer from the links above.

In **Settings**, **Rename FLAC files** defaults on for eligible recordings. Clear it before starting to keep original filenames across folders. The CLI uses this preference, and the track list lets you override it for an individual recording.

While processing is stopped, choose **Disc labels** in **Settings**. **Disc (numeric)** uses ordinary disc numbers. **Early/Late Show** preselects labels in reviews of verified combined shows, **Set** preselects labels for verified sets within one show, and **Automatic** preselects either. The choice saves immediately and is shared with the browser’s **Disc labels** settings. Open each edition’s review to confirm the label for that edition before applying.

**Automatically update verified checksums** defaults on. Track Tagger updates supported whole-file MD5 manifests when tags or filenames change. It can refresh a stale MD5 when an independent FLAC fingerprint matches the decoded audio. Clear the checkbox in **Settings** before starting to review checksum changes manually. The CLI shares this preference.

**Automatically create or rebuild .ffp files** also defaults on. Eligible recordings get a fingerprint for each accepted FLAC under its final filename. Copy writes the manifest in the destination. For a single CLI run, use `--auto-ffp=true` or `--auto-ffp=false`.

**Use US format for ambiguous dates** defaults on. Clear it in **Settings** before starting to require review when the notes and filenames leave both readings possible. Select **Offer suggestions from show notes** for optional offline assistance in the browser review.

Copy keeps source files unchanged and writes owned outputs to the destination. Update originals changes metadata in the source music folder. Both modes automatically process eligible recordings after they settle. Conflicting evidence and other review issues hold a recording for approval. Closing the browser leaves processing active.

The browser opens to the local review page when you start processing. To keep it closed the next time, select **Keep browser closed on start** in **Settings**. The preference saves immediately. **Session** shows how many recordings are waiting, ready, completed, or need attention. Use **Open browser** when a recording needs review, manual apply, recovery, or help with a failure. If Windows permits notifications, a session started with this preference also sends a notification when a new issue needs attention. Selecting the notification brings you back to **Session**. Use **Stop** when you want processing to end.

For a network share or mapped drive, Track Tagger selects polling automatically for UNC paths. You can also select **Use polling for network shares and mapped drives** in **Settings** for a mapped drive or other filesystem that does not report changes reliably. Polling observes changes every 15 seconds. Filesystem watches otherwise observe changes and reconcile periodically.

## Troubleshoot a revised recording with an extra track

If a revision stalls in review, preview a disposable copy of the entire recording. A dry-run transcript like this means one audio file has no matching entry in the notes:

```text
[needs-review] ...
  review: unmatched audio file: s2t11.flac
  review: track count mismatch: 10 listed titles, 11 audio files
```

1. Compare the numbered filenames with the revised notes. Check durations against any length report and listen where the evidence is ambiguous. Equal durations alone cannot identify a duplicate. In PowerShell, run `Get-FileHash -Algorithm SHA256 -LiteralPath '.\s2t10.flac','.\s2t11.flac'` from the working copy. Matching hashes establish that the entire files are identical. Different hashes can also reflect different tags.
2. Identify the extra file, select **Leave this file untouched** for it, and confirm the titles and numbers of the ten retained tracks. If their identities are unclear, keep the recording in review.
3. Open **Companion file changes**. With automatic fingerprint maintenance enabled, an older fingerprint list can produce a **Rebuild** action. Check the target path, the reported stale entries, and any competing files marked for removal.
4. In **Copy to another folder** or **Update originals**, approve the revision and choose **Save and apply**. Track Tagger verifies the retained audio and publishes the new fingerprint list under the final names. If audio verification fails, check the reported FLAC against your recording backup.

## Stop, quit, and recover

In **Settings**, under **When window closes**, choose **Keep running in the system tray** (the default) or **Quit Track Tagger**. The choice takes effect immediately and is remembered across launches. In tray mode, choose **Show Track Tagger** from the tray menu to reopen the window. In quit mode, closing the window stops the watcher and web service and exits the launcher. Use the tray menu's **Stop** to stop the watcher and web service while leaving the desktop app open. Use **Quit** to stop and exit. Stop or quit before disconnecting a drive or moving a collection.

If Windows, Track Tagger, or the computer stops during a write, relaunch the app and press Start using the same folders and mode. The app uses `%APPDATA%\track-tagger` as its state directory, so the write journal is available for recovery. Track Tagger stages the recording and its companion changes together, then moves files one at a time. Leave temporary files in place until recovery finishes. Check **History & undo** for the settings needed to resume a pending job. Keep the state directory for recovery and undo.

## Uninstall

Stop processing from the tray menu and choose **Quit** before uninstalling. Open Windows **Settings → Apps → Installed apps**, select **Track Tagger**, and uninstall it. The uninstaller removes program files and shortcuts, but retains `%APPDATA%\track-tagger` so you can keep your configuration, review decisions, job history, and undo information. Remove that directory yourself only if you intend to discard the history permanently.
