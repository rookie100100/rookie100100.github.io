// Where the API lives. On GitHub Pages the page calls the server running on
// Jamie's computer through Tailscale Funnel; anywhere else (the server serving
// the page itself) it uses the same origin.
window.QT_API = location.hostname.endsWith('github.io') ? 'https://o11.taile5695f.ts.net' : '';
