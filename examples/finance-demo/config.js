// The muster server this page loads its UI kit (and chat) from, for example
// 'https://muster.example.test'. Leave it empty to pass it in the address
// instead: index.html?muster=https://muster.example.test
//
// Set it when the page is served to anyone but you: when this (or the
// <meta name="muster-url"> in index.html) is set, the ?muster= parameter is
// ignored, so a link cannot make the page load scripts from another server.
window.MUSTER_URL = '';
