(() => {
  'use strict';

  const buttons = Array.from(document.querySelectorAll('#btnSaveFields, #btnSaveSettings'));
  const status = document.getElementById('settingsSaveStatus');
  let pendingRequest = null;
  let requestNumber = 0;

  function setStatus(message, type = '') {
    status.textContent = message;
    status.className = 'settings-save-status' + (type ? ' ' + type : '');
  }

  function setBusy(busy) {
    buttons.forEach((button) => { button.disabled = busy; });
  }

  function finishSave(result) {
    if (!pendingRequest) return;
    const { button, timeoutId } = pendingRequest;
    clearTimeout(timeoutId);
    pendingRequest = null;
    setBusy(false);

    if (result.ok) {
      setStatus(button.id === 'btnSaveFields' ? 'Поля таблицы сохранены' : 'Настройки сохранены', 'success');
    } else {
      setStatus(result.message || 'Не удалось сохранить настройки', 'error');
    }
  }

  async function saveServerConfigDirectly() {
    const configResponse = await fetch('/api/config');
    const configText = await configResponse.text();
    if (!configResponse.ok) throw new Error(configText || 'Не удалось получить настройки');
    const config = JSON.parse(configText);

    const saveResponse = await fetch('/api/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(config),
    });
    const resultText = await saveResponse.text();
    let result = {};
    try { result = resultText ? JSON.parse(resultText) : {}; } catch (_) {}
    if (!saveResponse.ok) throw new Error(result.error || 'Ошибка сохранения');
    if (result.warning) throw new Error(result.warning);
    return { ok: true };
  }

  function requestSave(button) {
    if (pendingRequest) return;
    const requestId = 'settings-' + Date.now() + '-' + (++requestNumber);
    setBusy(true);
    setStatus('Сохранение…');

    if (window.opener && !window.opener.closed) {
      const timeoutId = window.setTimeout(() => {
        finishSave({ ok: false, message: 'Главное окно не ответило. Повторите сохранение.' });
      }, 15000);
      pendingRequest = { requestId, button, timeoutId };
      try {
        window.opener.postMessage({ type: 'sayt-vigruzka:save-config', requestId }, window.location.origin);
      } catch (_) {
        finishSave({ ok: false, message: 'Не удалось связаться с главным окном' });
      }
      return;
    }

    pendingRequest = { button, timeoutId: 0 };
    saveServerConfigDirectly()
      .then(() => finishSave({ ok: true }))
      .catch((error) => finishSave({ ok: false, message: error.message }));
  }

  buttons.forEach((button) => {
    button.addEventListener('click', () => requestSave(button));
  });

  window.addEventListener('message', (event) => {
    if (event.origin !== window.location.origin || !pendingRequest) return;
    const message = event.data;
    if (!message || message.type !== 'sayt-vigruzka:save-config-result') return;
    if (message.requestId !== pendingRequest.requestId) return;
    finishSave({ ok: !!message.ok, message: message.message || '' });
  });
})();
