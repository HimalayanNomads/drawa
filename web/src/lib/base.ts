// Under the workspace hub the page lives at /w/<id>/ and its server's API under the same prefix; a plain drawa (and
// the Vite dev server) serves it at /, where the prefix is empty.
export const base = location.pathname.match(/^\/w\/[^/]+/)?.[0] ?? '';
