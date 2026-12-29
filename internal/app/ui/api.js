// Talking to the server: JSON in, JSON out. An error is {"error"} (ours) or {"message"} (opencode's).
globalThis.VR = globalThis.VR || {};
VR.api = (() => {
  const send = async (url, method, body) => {
    const res = await fetch(url, method == null ? undefined : {
      method,
      headers: body === undefined ? undefined : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body)
    });
    if (res.status === 204) return null;
    let out = null;
    try { out = await res.json(); } catch { /* an empty body is fine */ }
    if (!res.ok) {
      const err = new Error((out && (out.error || out.message)) || res.statusText || ("HTTP " + res.status));
      err.status = res.status;
      throw err;
    }
    return out;
  };
  // opencode takes the folder as location[directory]; the proxy at /api/oc adds its password.
  const dir = folder => "?location[directory]=" + encodeURIComponent(folder);
  return {
    info: () => send("/api/app/info"),
    gpu: () => send("/api/app/gpu"),
    gpuStart: () => send("/api/app/gpu/start", "POST"),
    gpuStop: () => send("/api/app/gpu/stop", "POST"),
    prefs: () => send("/api/app/prefs"),
    savePrefs: prefs => send("/api/app/prefs", "PUT", prefs),
    setup: () => send("/api/app/setup"),
    saveSetup: change => send("/api/app/setup", "PUT", change),
    scores: fresh => send("/api/app/scores" + (fresh ? "?fresh" : "")),
    usage: days => send("/api/app/usage?days=" + days),
    account: () => send("/api/app/account"),
    git: dirs => send("/api/app/git?" + dirs.map(d => "dir=" + encodeURIComponent(d)).join("&")),
    copy: (folder, name) => send("/api/app/copy", "POST", { folder, name }),
    github: fresh => send("/api/app/github" + (fresh ? "?fresh" : "")),
    createPull: (folder, title, body) => send("/api/app/github/pr", "POST", { folder, title, body }),
    mergePull: (folder, n) => send("/api/app/github/merge", "POST", { folder, n }),
    pickFolder: () => send("/api/app/folder", "POST"),
    openPage: url => send("/api/app/open", "POST", { url }),
    oc: (path, query) => send("/api/oc" + path + (query || "")),
    ocPost: (path, body) => send("/api/oc" + path, "POST", body === undefined ? {} : body),
    ocPatch: (path, body) => send("/api/oc" + path, "PATCH", body),
    ocPut: (path, body) => send("/api/oc" + path, "PUT", body),
    ocDelete: path => send("/api/oc" + path, "DELETE"),
    dirQuery: dir
  };
})();
