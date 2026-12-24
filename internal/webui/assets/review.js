"use strict";
(function () {
  function validDate(value) {
    if (/^(?:\d{3}x-xx|\d{4}-(?:xx|0[1-9]|1[0-2]))-xx$/i.test(value)) return !value.startsWith("0000");
    if (!/^\d{4}(-\d{2})?(-\d{2})?$/.test(value)) return false;
    const parts = value.split("-").map(Number);
    if (parts[0] < 1) return false;
    if (parts.length > 1 && (parts[1] < 1 || parts[1] > 12)) return false;
    if (parts.length === 3) {
      const leap = parts[0] % 4 === 0 && (parts[0] % 100 !== 0 || parts[0] % 400 === 0);
      const days = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
      if (parts[2] < 1 || parts[2] > days[parts[1] - 1]) return false;
    }
    return true;
  }
  function actionState({ reviewed, writable, status, changed, approved, valid, submitting, validated = true, noShowNotes = false }) {
    const saved = reviewed && !changed;
    const eligible = status === "ready" || status === "failed" ||
      (approved && changed && (status === "completed" || status === "needs-review")) ||
      (approved && status === "needs-review");
    const save = validated && approved && valid && !submitting;
    const apply = validated && valid && writable && eligible && (approved || saved) && !submitting;
    let help = "Check the approval box to save your review.";
    if (submitting) help = "Submitting review; please wait.";
    else if (!validated) help = "Library validation is still running. Refresh this recording when it completes before saving or applying.";
    else if (noShowNotes && !changed) help = "Enter and approve tags to apply changes manually.";
    else if (!valid) help = "Complete the required fields, a valid date or Date unknown, and unique positive disc/track numbers.";
    else if (!writable) help = "Preview mode: you can save an approved review. Restart in write or copy mode to apply it.";
    else if (status === "waiting") help = "Files are waiting to settle or become locally available. You can save a review; refresh before applying.";
    else if (status === "completed" && !changed) help = "This recording is already applied. Edit and approve a change to apply an updated review.";
    else if (changed && !approved) help = "Your edits need approval before you can save or apply them.";
    else if (saved && !approved) help = "Apply the unchanged saved review, or check approval to save a new review.";
    else if (approved) help = "Save your review, or save it and apply now.";
    return { save, apply, label: !approved && saved ? "Apply saved review" : "Save and apply", help };
  }
  function suggestionEdit(proposal, draft, selected) {
    const locations = proposal.field === "VENUE" || proposal.field === "CITY";
    const albumManaged = selected.album !== null && selected.album === draft.album;
    const date = draft.dateUnknown ? "" : draft.date.trim();
    let album;
    let venue = selected.venue ?? proposal.albumVenue ?? "";
    let city = selected.city ?? proposal.albumCity ?? "";
    if (locations) {
      if (!proposal.albumSafe || (!albumManaged && (selected.album !== null || draft.album !== proposal.current))) return null;
      if (proposal.field === "VENUE") venue = proposal.value;
      else city = proposal.value;
      const location = [venue, city].filter(Boolean).join(", ");
      album = [date, location].filter(Boolean).join(" - ");
      return { target: "album", value: album, selection: { album, venue, city, location } };
    }
    if (proposal.field === "ARTIST") return { target: "artist", value: proposal.value };
    if (proposal.field !== "DATE") return null;
    const originalLocation = proposal.albumVenue ? [proposal.albumVenue, proposal.albumCity].filter(Boolean).join(", ") : "";
    const albumCanFollowDate = albumManaged || (proposal.albumSafe && selected.album === null && draft.album === (proposal.currentAlbum ?? ""));
    const location = albumManaged ? selected.location : originalLocation;
    if (albumCanFollowDate) {
      album = albumManaged ? [proposal.value, location].filter(Boolean).join(" - ") : proposal.album;
    }
    return {
      target: "date", value: proposal.value, album,
      selection: albumCanFollowDate ? { album, venue, city, location } : undefined,
    };
  }
  function initNoteSuggestions(form, panel) {
    const request = document.getElementById("find-note-suggestions");
    const status = document.getElementById("note-suggestion-status");
    const results = document.getElementById("note-suggestion-results");
    const fields = form.elements;
    const input = name => fields.namedItem(name);
    const snapshot = () => ({
      artist: input("artist").value, date: input("date").value, album: input("album").value,
      dateUnknown: input("date_unknown").checked,
    });
    const labels = { ARTIST: "Artist", DATE: "Concert date", VENUE: "Venue", CITY: "City" };
    let selected = { album: null };
    let updates = [];
    const refresh = () => updates.forEach(update => update());
    function element(tag, text) {
      const node = document.createElement(tag);
      node.textContent = text;
      return node;
    }
    function asDraft(name, value) {
      const control = input(name);
      control.value = value;
      control.dispatchEvent(new Event("input", { bubbles: true }));
    }
    function show(proposal) {
      if (!Object.hasOwn(labels, proposal.field) || !proposal.value || !proposal.quote) return;
      const location = proposal.field === "VENUE" || proposal.field === "CITY";
      const card = element("article", "");
      card.className = "note-suggestion";
      card.append(element("h4", labels[proposal.field]), element("p", proposal.note + " · line " + (proposal.line + 1)));
      const evidence = element("pre", "");
      const letters = Array.from(proposal.context || "");
      if (letters.slice(proposal.start, proposal.end).join("") === proposal.quote) {
        evidence.append(letters.slice(0, proposal.start).join(""), element("mark", proposal.quote),
          letters.slice(proposal.end).join(""));
      } else {
        evidence.append(element("mark", proposal.quote));
      }
      const details = element("dl", "");
      const current = element("dd", "");
      const proposed = element("dd", "");
      const album = element("dd", "");
      const albumLabel = element("dt", "Proposed album");
      const currentAlbum = element("dd", "");
      details.append(element("dt", "Current"), current, element("dt", "Suggestion"), proposed);
      if (location) details.append(element("dt", "Current album"), currentAlbum);
      details.append(albumLabel, album);
      const use = element("button", "Use in draft");
      use.type = "button";
      const copy = element("button", "Copy suggestion");
      copy.type = "button";
      const preserved = element("p", "Your album stays as entered. You can copy the location and edit the album yourself.");
      preserved.className = "count";
      const canCopy = Boolean(navigator.clipboard?.writeText);
      const update = () => {
        const draft = snapshot();
        const edit = suggestionEdit(proposal, draft, selected);
        const currentValue = location ? draft.album : draft[proposal.field.toLowerCase()];
        const currentLocation = proposal.field === "VENUE"
          ? (selected.venue ?? proposal.albumVenue) : (selected.city ?? proposal.albumCity);
        current.textContent = (location ? currentLocation : currentValue) ||
          (proposal.field === "DATE" && draft.dateUnknown ? "Date unknown" : "Empty");
        currentAlbum.textContent = draft.album || "Empty";
        proposed.textContent = proposal.value;
        const albumPreview = location ? edit?.value : edit?.album;
        album.hidden = albumLabel.hidden = albumPreview === undefined;
        album.textContent = albumPreview || "";
        use.hidden = !edit;
        use.disabled = !edit || (edit.value === currentValue && edit.album === undefined);
        preserved.hidden = !location || Boolean(edit);
        copy.hidden = !canCopy || !location || Boolean(edit);
      };
      use.addEventListener("click", () => {
        const edit = suggestionEdit(proposal, snapshot(), selected);
        if (!edit) return;
        if (edit.selection) selected = edit.selection;
        if (edit.target === "date") input("date_unknown").checked = false;
        asDraft(edit.target, edit.value);
        if (edit.album !== undefined) asDraft("album", edit.album);
        input(edit.target).focus();
        status.textContent = "Copied into your draft. Review and approve your changes before saving.";
      });
      copy.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(proposal.value);
          status.textContent = "Copied suggestion to the clipboard.";
        } catch {
          status.textContent = "Clipboard unavailable. Select the suggestion text to copy it.";
        }
      });
      card.append(details, evidence, use, preserved, copy);
      results.append(card);
      updates.push(update);
      update();
    }
    panel.hidden = false;
    form.addEventListener("input", refresh);
    form.addEventListener("change", refresh);
    request.addEventListener("click", async () => {
      request.disabled = true;
      results.replaceChildren();
      updates = [];
      status.textContent = "Checking show notes…";
      const body = new URLSearchParams();
      for (const name of ["id", "csrf", "fingerprint"]) body.set(name, input(name).value);
      try {
        const response = await fetch("/note-suggestions", { method: "POST", body });
        if (response.status === 429) {
          status.textContent = "Another note check is running. Try again in a moment.";
          return;
        }
        if (response.status === 409) {
          status.textContent = "This recording changed. Refresh the review before checking suggestions again.";
          return;
        }
        if (!response.ok) throw new Error("suggestions unavailable");
        for (const proposal of await response.json()) show(proposal);
        status.textContent = updates.length ? "" : "No suggestions for these notes.";
      } catch {
        status.textContent = "Could not check note suggestions. You can continue editing the review.";
      } finally {
        request.disabled = false;
      }
    });
  }
  if (typeof module !== "undefined") module.exports = { actionState, validDate, suggestionEdit };
  if (typeof document === "undefined") return;
  for (const button of document.querySelectorAll(".copy-note")) {
    const note = document.getElementById(button.getAttribute("aria-controls"));
    const status = button.closest(".original-note").querySelector('[role="status"]');
    button.hidden = false;
    button.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(note.textContent);
        status.textContent = "Notes copied.";
      } catch {
        note.focus();
        const range = document.createRange();
        range.selectNodeContents(note);
        const selection = window.getSelection();
        selection.removeAllRanges();
        selection.addRange(range);
        status.textContent = "Notes selected. Use your browser’s Copy command.";
      }
    });
  }
  const settings = document.getElementById("filename-settings");
  if (settings) {
    const input = settings.elements.namedItem("filename_format");
    const example = document.getElementById("filename-example-name");
    const feedback = document.getElementById("filename-example-message");
    const reset = document.getElementById("filename-reset");
    let timer;
    let revision = 0;
    function showPreview(name, message) {
      example.textContent = name;
      example.hidden = !name;
      feedback.textContent = message;
      feedback.hidden = !message;
    }
    function previewFormat() {
      const currentRevision = ++revision;
      input.setCustomValidity("");
      window.clearTimeout(timer);
      if (!input.value) {
        showPreview("", "Enter a filename format to see a sample.");
        return;
      }
      const draft = new URLSearchParams(new FormData(settings));
      showPreview("", "");
      timer = window.setTimeout(async () => {
        try {
          const response = await fetch("/settings/filename-example", {method: "POST", body: draft});
          const message = (await response.text()).trim();
          if (currentRevision !== revision) return;
          if (response.ok) {
            showPreview(message, "");
          } else if (response.status === 400) {
            input.setCustomValidity(message);
            showPreview("", message);
          } else {
            showPreview("", "Could not load the sample filename.");
          }
        } catch {
          if (currentRevision === revision) showPreview("", "Could not load the sample filename.");
        }
      }, 150);
    }
    input.setCustomValidity(feedback.textContent);
    input.addEventListener("input", previewFormat);
    reset.addEventListener("click", () => {
      input.value = reset.dataset.default;
      previewFormat();
    });
  }
  const form = document.getElementById("review-form");
  if (!form) return;
  const save = document.getElementById("save-review");
  const apply = document.getElementById("apply-review");
  const help = document.getElementById("review-help");
  const approve = form.elements.namedItem("approve");
  const artwork = form.elements.namedItem("artwork");
  const artworkPreview = document.getElementById("artwork-preview");
  const artworkStatus = document.getElementById("artwork-preview-status");
  let previewImage = artworkPreview?.querySelector("img");
  let previewedArtwork;
  function updateArtworkPreview() {
    if (!artworkPreview) return;
    const option = artwork.selectedOptions[0];
    const selection = option?.value || "";
    if (selection === previewedArtwork) return;
    previewedArtwork = selection;
    const url = option?.dataset.previewUrl;
    if (!url) {
      previewImage = null;
      artworkPreview.replaceChildren();
      artworkStatus.textContent = selection ? "Artwork preview unavailable." : "";
      return;
    }
    const initial = previewImage?.getAttribute("src") === url;
    const image = initial ? previewImage : document.createElement("img");
    previewImage = image;
    image.alt = "Artwork preview for " + option.textContent;
    function loaded(success) {
      if (image !== previewImage) return;
      image.hidden = !success;
      artworkStatus.textContent = success ? "" : "Could not load this artwork preview.";
    }
    image.addEventListener("load", () => loaded(true));
    image.addEventListener("error", () => loaded(false));
    if (initial && image.complete) {
      loaded(image.naturalWidth > 0);
    } else {
      image.hidden = true;
      artworkStatus.textContent = "Loading artwork preview…";
      if (!initial) {
        artworkPreview.replaceChildren(image);
        image.src = url;
      }
    }
  }
  const notesSignature = form.elements.namedItem("notes_signature");
  const notesTarget = form.elements.namedItem("notes_target");
  function updateNotesPreview() {
    if (!notesSignature) return;
    document.getElementById("notes-signature-preview").hidden = !notesSignature.checked;
    const selected = notesTarget?.selectedOptions[0];
    const target = document.getElementById("notes-preview-target");
    const addition = document.getElementById("notes-preview-addition");
    const reason = document.getElementById("notes-preview-reason");
    const addedText = selected?.dataset.addition || "";
    target.hidden = addition.hidden = !addedText;
    target.querySelector("code").textContent = selected?.dataset.target || "";
    addition.textContent = addedText;
    reason.textContent = selected?.dataset.reason ||
      (notesTarget ? (selected?.value ? "" : "Choose which show-notes file to edit.") : "No local show-notes file is available.");
  }
  const fields = Array.from(form.elements).filter(el => el.name && !["csrf", "id", "fingerprint", "approve"].includes(el.name));
  const rename = form.elements.namedItem("rename_files");
  const showDiscNumbers = form.elements.namedItem("show_disc_numbers");
  const omitDiscTags = form.elements.namedItem("omit_disc_tags");
  const labelsSuggested = showDiscNumbers?.dataset?.suggested === "true";
  const titles = fields.filter(el => el.name === "track_title");
  const discs = fields.filter(el => el.name === "track_disc");
  const numbers = fields.filter(el => el.name === "track_number");
  const skips = fields.filter(el => el.name === "track_skip");
  const files = fields.filter(el => el.name === "track_file");
  const discLabels = showDiscNumbers ? discs.map(disc => disc.parentElement.querySelector(".show-disc-label")) : [];
  function updateDiscLabels() {
    let allVerified = true;
    for (const [i, label] of discLabels.entries()) {
      const included = !skips[i]?.checked;
      const verified = Boolean(label) && Number(discs[i].value) === Number(discs[i].defaultValue) &&
        Number(numbers[i].value) === Number(numbers[i].defaultValue);
      if (label) label.hidden = !showDiscNumbers.checked || !verified || !included;
      if (included && !verified) allVerified = false;
    }
    return allVerified;
  }
  function snapshot(compareApprovedTags = false) {
    return JSON.stringify(fields.map(el => {
      if (compareApprovedTags && labelsSuggested && el === showDiscNumbers) return false;
      return el.type === "checkbox" ? el.checked : el.value;
    }));
  }
  const refreshChecksumPreview = document.getElementById("refresh-checksum-preview");
  const checksumResult = document.getElementById("checksum-preview");
  const reportPreview = document.getElementById("report-preview");
  const reportRows = document.getElementById("report-rows");
  const hasReports = form.dataset.hasReports === "true";
  const autoFFP = form.dataset.autoFfp === "true";
  const ffpOnApproval = form.dataset.autoFfpOnApproval === "true";
  let previewDraft, previewTimer;
  let previewRequest = 0;
  let previewPending = false;
  let previewVerified = false;
  let previewFFPApproval = false;
  let manifestBlocker = "";
  function scheduleChecksumPreview(draft, refresh, ffpApproval) {
    const approvalChanged = ffpApproval !== previewFFPApproval;
    if (draft === previewDraft && !approvalChanged && (!refresh || previewPending || previewVerified)) return;
    const check = draft !== null && (refresh || approvalChanged || previewDraft === undefined);
    previewDraft = draft;
    previewFFPApproval = ffpApproval;
    const request = ++previewRequest;
    window.clearTimeout(previewTimer);
    manifestBlocker = "";
    previewPending = check;
    previewVerified = false;
    refreshChecksumPreview.hidden = draft === null || check;
    checksumResult.hidden = draft === null;
    if (reportPreview) {
      reportPreview.hidden = true;
      reportRows.textContent = "";
    }
    checksumResult.textContent = check ? "Checking companion files…" :
      draft === null ? "" : "Refresh to check companion files for this draft.";
    if (!check) return;
    const body = new URLSearchParams(new FormData(form));
    previewTimer = window.setTimeout(async () => {
      try {
        const response = await fetch("/preview-checksums", { method: "POST", body });
        if (!response.ok) throw new Error((await response.text()).trim());
        const preview = await response.json();
        if (request !== previewRequest) return;
        checksumResult.textContent = [preview.changes, preview.blocker].filter(Boolean).join("\n");
        if (reportPreview && preview.reportRows) {
          reportRows.textContent = preview.reportRows;
          reportPreview.hidden = false;
        }
        manifestBlocker = preview.blocker;
        previewVerified = true;
      } catch (error) {
        if (request !== previewRequest) return;
        checksumResult.textContent = error.message || "Could not check companion files.";
        refreshChecksumPreview.hidden = false;
      } finally {
        if (request === previewRequest) {
          previewPending = false;
          update();
        }
      }
    }, 250);
  }
  if (refreshChecksumPreview) refreshChecksumPreview.addEventListener("click", () => update(true));
  const baseline = snapshot();
  const tagBaseline = snapshot(true);
  let submitting = false;
  let navigationApproved = false;
  function valid() {
    const value = name => form.elements.namedItem(name).value.trim();
    const date = value("date");
    if (form.elements.namedItem("date_unknown").checked ? date !== "" : !validDate(date)) return false;
    if (!value("artist") || !value("album")) return false;
    const keys = new Set();
    for (let i = 0; i < discs.length; i++) {
      if (skips[i]?.checked) continue;
      if (!/^\d+$/.test(discs[i].value) || !/^\d+$/.test(numbers[i].value) || !titles[i].value.trim()) return false;
      const disc = BigInt(discs[i].value);
      const number = BigInt(numbers[i].value);
      if (disc < 1 || number < 1 || disc > 9223372036854775807n || number > 9223372036854775807n) return false;
      const key = disc + "/" + number;
      if (keys.has(key)) return false;
      keys.add(key);
    }
    return keys.size > 0 && form.checkValidity();
  }
  let nameDraft, nameTimer, nameRequest = 0, nameError = "", namesPending = false;
  function previewNames(draft) {
    if (draft === nameDraft) return;
    nameDraft = draft;
    const request = ++nameRequest;
    window.clearTimeout(nameTimer);
    nameError = "";
    namesPending = Boolean(draft);
    const labels = files.map(file => file.closest("td").querySelector(".proposed-filename"));
    for (const label of labels) {
      label.hidden = true;
      label.textContent = "";
    }
    if (!draft) return;
    const body = new URLSearchParams(new FormData(form));
    nameTimer = window.setTimeout(async () => {
      try {
        const response = await fetch("/preview-filenames", { method: "POST", body });
        if (!response.ok) throw new Error((await response.text()).trim());
        const names = await response.json();
        if (request !== nameRequest) return;
        labels.forEach((label, i) => {
          const keepDate = !skips[i].checked && label.dataset.preserveFilenameDate === "true";
          label.hidden = !keepDate && names[i] === label.dataset.original;
          label.textContent = keepDate ? "Keep filename for the concert date" : "Proposed: " + names[i];
        });
      } catch (error) {
        if (request === nameRequest) nameError = error.message || "Could not preview filenames. Refresh to retry.";
      } finally {
        if (request === nameRequest) {
          namesPending = false;
          update();
        }
      }
    }, 150);
  }
  function update(refreshCompanions = false) {
    updateArtworkPreview();
    updateNotesPreview();
    skips.forEach((el, i) => {
      for (const field of [titles[i], discs[i], numbers[i]]) {
        field.required = !el.checked;
        field.readOnly = el.checked;
      }
    });
    const showDiscsValid = updateDiscLabels() || !showDiscNumbers?.checked;
    const omitDiscsValid = !omitDiscTags?.checked || discs.every((disc, i) => skips[i]?.checked || Number(disc.value) === 1);
    const formValid = valid() && showDiscsValid && omitDiscsValid;
    const draft = snapshot();
    const validated = form.dataset.validated !== "false";
    if (form.elements.namedItem("filename_format")) previewNames(validated && formValid && rename.checked ? draft : null);
    const ffpApproval = ffpOnApproval && approve.checked;
    if (checksumResult) scheduleChecksumPreview(validated && formValid ? draft : null, refreshCompanions, ffpApproval);
    const state = actionState({ reviewed: form.dataset.reviewed === "true", writable: form.dataset.writable === "true", status: form.dataset.status, changed: draft !== tagBaseline, approved: approve.checked, valid: formValid, submitting, validated, noShowNotes: form.dataset.noShowNotes === "true" });
    if (validated && !showDiscsValid) state.help = "Keep the verified disc and track numbers, leave unmatched files untouched, or clear the labels option.";
    if (validated && !omitDiscsValid) state.help = "Use disc 1 for every included track or clear Omit disc tags for this recording.";
    if (state.apply && previewPending) {
      state.apply = false;
      state.help = "Checking companion files before applying…";
    }
    if (manifestBlocker) {
      state.apply = false;
      state.help = manifestBlocker;
    }
    const checkSave = state.save && (autoFFP || ffpOnApproval || hasReports);
    if ((checkSave || (hasReports && state.apply)) && (!previewVerified || manifestBlocker)) {
      state.save = state.apply = false;
      state.help = manifestBlocker || (previewPending ? "Checking companion files before saving…" : "Refresh the companion preview before saving.");
    }
    if (namesPending || nameError) {
      state.save = state.apply = false;
      state.help = nameError || "Checking proposed filenames…";
    }
    save.disabled = !state.save;
    if (apply) { apply.disabled = !state.apply; apply.textContent = state.label; }
    help.textContent = state.help;
    return state;
  }
  function edited(event = {}) {
    if (event.target !== approve && fields.includes(event.target)) approve.checked = false;
    const refreshForApproval = (autoFFP || hasReports) && event.target === approve && approve.checked;
    update(refreshForApproval || ["cleanup_md5", "rename_files", "show_disc_numbers", "omit_disc_tags", "notes_signature", "notes_target"].includes(event.target?.name));
  }
  form.addEventListener("input", edited);
  form.addEventListener("change", edited);
  window.addEventListener("beforeunload", event => {
    if (!submitting && !navigationApproved && snapshot() !== baseline) {
      event.preventDefault();
      event.returnValue = "";
    }
  });
  document.addEventListener("click", event => {
    const link = event.target.closest("a[href]");
    if (!link || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || link.target === "_blank" || link.hasAttribute("download")) return;
    const destination = new URL(link.href, window.location.href);
    if (destination.origin === window.location.origin && destination.pathname === window.location.pathname && destination.search === window.location.search) return;
    if (submitting || snapshot() === baseline) return;
    if (!window.confirm("Leave this review and discard your unsaved changes?")) event.preventDefault();
    else navigationApproved = true;
  });
  form.addEventListener("submit", event => {
    const state = update();
    const applying = apply && event.submitter === apply;
    if (!(applying ? state.apply : state.save)) { event.preventDefault(); return; }
    form.action = applying ? "/apply" : "/review";
    submitting = true;
    update();
  });
  window.addEventListener("pageshow", () => { submitting = false; navigationApproved = false; update(); });
  update();
  const suggestionPanel = document.getElementById("note-suggestions");
  if (suggestionPanel) initNoteSuggestions(form, suggestionPanel);
})();
