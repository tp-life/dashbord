// Polls the shell for backend startup progress. The shell navigates this window to the panel when
// the backend is ready; here we only show failures (docs/plans/desktop-app.md §5.1).
(function () {
  var ipc = window.__TAURI_INTERNALS__
  if (!ipc) return
  var invoke = function (cmd) { return ipc.invoke(cmd) }
  var timer = null

  function poll() {
    invoke('splash_status').then(function (p) {
      if (p.state === 'failed') {
        document.getElementById('msg').textContent = p.message
        document.getElementById('log').textContent = p.log
        document.body.classList.add('failed')
        return
      }
      document.body.classList.remove('failed')
      timer = setTimeout(poll, 250)
    }, function () { timer = setTimeout(poll, 1000) })
  }

  document.getElementById('retry').addEventListener('click', function () {
    clearTimeout(timer)
    document.body.classList.remove('failed')
    invoke('splash_retry').then(function () { setTimeout(poll, 300) })
  })
  document.getElementById('openlog').addEventListener('click', function () { invoke('splash_open_log') })
  poll()
})()
