// 系统配置：外部工作事项连接、自检、字段/状态映射与立即同步。
// 连接自持飞书应用 App ID / App Secret（Secret 加密保存、只写不回显），
// 不依赖「通道管理」里的聊天机器人。
const WM_STATUS_ACTIONS = [
  ['start_sop', '启动 SOP'],
  ['ignore', '仅同步 / 忽略'],
  ['pause', '暂停当前执行'],
  ['cancel', '取消当前执行'],
  ['restart', '重启（先取消再派发）'],
  ['writeback', '回写外部状态'],
];
let wmPageState = { loaded: false, connection: null, fieldMappings: [], fieldPreview: [], fieldPreviewError: '', statusMappings: [], loading: false };

function wmIcon(name, size = 15) {
  return `<svg class="agent-icon harness-icon" data-icon="${escapeHTML(name)}" width="${size}" height="${size}" aria-hidden="true" focusable="false"></svg>`;
}

function wmReadiness(conn) {
  const state = String(conn?.readiness?.state || '').trim();
  const message = String(conn?.readiness?.message || '').trim();
  if (state === 'ready') return { tone: 'success', label: '连接正常', message };
  if (!state) return { tone: 'neutral', label: '未自检', message: '保存后执行一次连接自检' };
  return { tone: 'error', label: state === 'not_ready' ? '未就绪' : '需要检查', message: message || '连接自检未通过' };
}

function wmBadge(tone, label, icon = '') {
  const glyph = icon ? `<span class="hui-badge-glyph" aria-hidden="true">${wmIcon(icon, 12)}</span>` : '';
  return `<span class="hui-badge" data-size="sm" data-tone="${tone}">${glyph}<span class="hui-badge-label">${escapeHTML(label)}</span></span>`;
}

function wmLoading(text) {
  return `<div class="wm-loading" role="status">${wmIcon('arc-spinner', 16)}<span>${escapeHTML(text)}</span></div>`;
}

function wmNotice(title, body, isError = false) {
  return `<div class="wm-notice${isError ? ' is-error' : ''}">${wmIcon(isError ? 'alert' : 'info', 18)}<div><b>${escapeHTML(title)}</b><p>${escapeHTML(body)}</p></div></div>`;
}

async function loadSystemConfigPage() {
  const host = $('#systemConfigContent');
  if (!host) return;
  if (!isPlatformAdmin()) {
    host.innerHTML = wmNotice('仅平台管理员可配置', '外部工作事项连接、映射与同步配置对所有成员只读。');
    return;
  }
  if (wmPageState.loading) return;
  wmPageState.loading = true;
  host.innerHTML = wmLoading('正在加载外部工作事项连接…');
  try {
    const data = await api('/api/work-management/connections', { silent: true });
    const list = data?.connections || [];
    wmPageState.connection = list[0] || null;
    wmPageState.fieldMappings = [];
    wmPageState.fieldPreview = [];
    wmPageState.fieldPreviewError = '';
    wmPageState.statusMappings = [];
    if (wmPageState.connection?.id) {
      const detail = await api(`/api/work-management/connections/${encodeURIComponent(wmPageState.connection.id)}`, { silent: true });
      wmPageState.connection = detail?.connection || wmPageState.connection;
      wmPageState.fieldMappings = detail?.fieldMappings || [];
      wmPageState.statusMappings = detail?.statusMappings || [];
      try {
        const preview = await api(`/api/work-management/connections/${encodeURIComponent(wmPageState.connection.id)}/fields/preview`, { silent: true });
        wmPageState.fieldPreview = preview?.fields || [];
      } catch (error) {
        wmPageState.fieldPreviewError = error.message;
      }
    }
    wmPageState.loaded = true;
    renderSystemConfigPage();
  } catch (error) {
    host.innerHTML = wmNotice('无法加载连接配置', error.message, true);
  } finally {
    wmPageState.loading = false;
  }
}

function wmProjectOptions(selected) {
  return (state.data.projects || []).map(project =>
    `<option value="${escapeHTML(project.id)}"${project.id === selected ? ' selected' : ''}>${escapeHTML(project.name || project.id)}</option>`).join('');
}

function wmWorkflowOptions(selected) {
  const workflows = typeof catalogWorkflows === 'function' ? catalogWorkflows() : (state.data.workflows || []);
  return `<option value="">选择 SOP</option>` + workflows.map(workflow =>
    `<option value="${escapeHTML(workflow.id)}"${workflow.id === selected ? ' selected' : ''}>${escapeHTML(workflow.name || workflow.id)}</option>`).join('');
}

function renderSystemConfigPage() {
  const host = $('#systemConfigContent');
  if (!host) return;
  const conn = wmPageState.connection || {};
  const readiness = wmReadiness(conn);
  const where = conn.id ? `${wmBadge(readiness.tone, readiness.label, readiness.tone === 'success' ? 'check' : readiness.tone === 'error' ? 'alert' : 'clock')}${readiness.message && readiness.message !== readiness.label ? `<span class="wm-readiness-msg">${escapeHTML(readiness.message)}</span>` : ''}` : '';
  host.innerHTML = `<div class="wm-grid">
    <section class="wm-panel wm-connection-panel" aria-label="连接配置">
      <header class="wm-panel-head"><div><h2>连接配置${conn.name ? ` · ${escapeHTML(conn.name)}` : ''}</h2><p>首期单连接：一个飞书应用、一个多维表格 Base、一张主表。</p></div><div class="wm-panel-badge">${where}</div></header>
      <form id="wmConnectionForm" class="wm-form" autocomplete="off">
        <input type="hidden" name="id" value="${escapeHTML(conn.id || '')}">
        <label class="wm-field"><span>连接名称</span><input name="name" value="${escapeHTML(conn.name || '飞书需求主表')}" placeholder="例如：飞书需求主表"></label>
        <div class="wm-row">
          <label class="wm-field"><span>平台</span><input name="platform" value="feishu_bitable" readonly></label>
          <label class="wm-field"><span>飞书应用 App ID</span><input name="appId" value="${escapeHTML(conn.appId || '')}" placeholder="cli_…" autocomplete="off"></label>
        </div>
        <label class="wm-field"><span>飞书应用 App Secret</span><input name="appSecret" type="password" value="" autocomplete="new-password" placeholder="${conn.secretConfigured ? '已配置 · 留空保留，填写则替换' : '填写 App Secret'}"></label>
        <div class="wm-row">
          <label class="wm-field"><span>Base app_token</span><input name="baseAppToken" value="${escapeHTML(conn.baseAppToken || '')}" placeholder="bascn…"></label>
          <label class="wm-field"><span>数据表 table_id</span><input name="tableId" value="${escapeHTML(conn.tableId || '')}" placeholder="tbl…"></label>
        </div>
        <label class="wm-field"><span>默认项目</span><select name="defaultProjectId">${wmProjectOptions(conn.defaultProjectId)}</select></label>
        <div class="wm-switches">
          <label class="wm-switch"><input type="checkbox" class="hui-switch" name="enabled" role="switch"${conn.enabled === false ? '' : ' checked'}><span><b>启用连接</b><small>停用后不再触发执行，也不允许立即同步</small></span></label>
          <label class="wm-switch"><input type="checkbox" class="hui-switch" name="allowWriteback" role="switch"${conn.allowWriteback ? ' checked' : ''}><span><b>允许回写外部状态</b><small>默认关闭；只有状态映射显式声明回写时才写入外部平台</small></span></label>
        </div>
        <div class="wm-actions">
          <button type="button" class="button primary" data-wm-save>保存连接</button>
          <button type="button" class="button ghost" data-wm-verify${conn.id ? '' : ' disabled'}>连接自检</button>
          <button type="button" class="button ghost" data-wm-sync${conn.id ? '' : ' disabled'}>立即同步</button>
          <button type="button" class="button danger-outline" data-wm-delete${conn.id ? '' : ' hidden'}>删除连接</button>
        </div>
        <p class="wm-hint">飞书应用需加入目标 Base 的协作者并授予「可管理」，开通多维表格读写、字段创建和云文档事件订阅，并在开发者后台选择「使用长连接接收事件」。App Secret 加密保存，保存后不再回显。</p>
      </form>
    </section>

    <section class="wm-panel" aria-label="表结构">
      <header class="wm-panel-head"><div><h2>表结构</h2><p>绑定后自动识别规范字段；只创建缺失字段，不重命名、不删除已有字段。</p></div></header>
      <div class="wm-actions">
        <button type="button" class="button ghost" data-wm-preview-fields${conn.id ? '' : ' disabled'}>识别表结构</button>
        <button type="button" class="button primary" data-wm-provision-fields${conn.id ? '' : ' disabled'}>确认初始化</button>
      </div>
      ${wmFieldPreviewPanel()}
    </section>

    <section class="wm-panel" aria-label="状态映射">
      <header class="wm-panel-head"><div><h2>状态映射</h2><p>外部业务状态进入某个值时触发对应动作；未知状态只同步、不触发。</p></div><button type="button" class="button ghost small" data-wm-add-status${conn.id ? '' : ' disabled'}>${wmIcon('plus', 14)}新增状态</button></header>
      <form id="wmStatusMappings" class="wm-form">${wmStatusRows()}
        <div class="wm-actions"><button type="button" class="button primary" data-wm-save-statuses${conn.id ? '' : ' disabled'}>保存状态映射</button></div>
      </form>
    </section>
  </div>`;
  bindSystemConfigActions();
}

function wmFieldPreviewPanel() {
  if (!wmPageState.connection?.id) return '<p class="wm-empty">先保存连接，再识别表结构。</p>';
  if (wmPageState.fieldPreviewError) return wmNotice('无法识别表结构', wmPageState.fieldPreviewError, true);
  const rows = wmPageState.fieldPreview || [];
  if (!rows.length) return '<p class="wm-empty">点击「识别表结构」查看将创建或复用的字段。</p>';
  const items = rows.map(row => {
    const reuse = row.status === 'reuse';
    const badge = reuse ? wmBadge('success', '复用', 'check') : wmBadge('neutral', '将创建', 'plus');
    return `<div class="wm-field-preview-row" data-field="${escapeHTML(row.field)}">
      <div><b>${escapeHTML(row.name)}</b>${row.required ? '<span class="wm-required">必填</span>' : ''}</div>
      <div class="wm-field-preview-meta">${badge}${row.externalFieldId ? `<code>${escapeHTML(row.externalFieldId)}</code>` : ''}</div>
    </div>`;
  }).join('');
  const needs = rows.some(row => row.status === 'create');
  const hint = needs
    ? '确认后会调用飞书 API 创建缺失字段；已有字段不会被重命名或删除。'
    : '规范字段已齐全，可以直接执行连接自检并同步。';
  return `<div class="wm-field-preview">${items}</div><p class="wm-hint">${escapeHTML(hint)}</p>`;
}

function wmStatusRows() {
  const rows = wmPageState.statusMappings || [];
  if (!rows.length) return '<p class="wm-empty">还没有状态映射。新增一条后，选择外部状态和对应动作。</p>';
  return rows.map((row, index) => wmStatusRow(row, index)).join('');
}

function wmStatusRow(row = {}, index = 0) {
  const action = row.action || 'ignore';
  return `<div class="wm-status-row" data-status-row>
    <label class="wm-field"><span>外部状态</span><input name="externalStatus" value="${escapeHTML(row.externalStatus || '')}" placeholder="例如：开发中"></label>
    <label class="wm-field"><span>动作</span><select name="action">${WM_STATUS_ACTIONS.map(([value, label]) => `<option value="${value}"${action === value ? ' selected' : ''}>${escapeHTML(label)}</option>`).join('')}</select></label>
    <label class="wm-field" data-status-workflow><span>启动 SOP</span><select name="workflowId">${wmWorkflowOptions(row.workflowId)}</select></label>
    <label class="wm-field" data-status-writeback><span>回写状态</span><input name="writebackStatus" value="${escapeHTML(row.writebackStatus || '')}" placeholder="例如：已排期"></label>
    <label class="wm-field wm-awaiting"><span>等待业务审批</span><input type="checkbox" class="hui-switch" name="awaitingApproval" role="switch"${row.awaitingApproval ? ' checked' : ''} aria-label="该外部状态表示等待业务审批"></label>
    <button type="button" class="button ghost small wm-remove" data-wm-remove-status="${index}" aria-label="删除状态映射">${wmIcon('trash', 14)}删除</button>
  </div>`;
}

function wmSyncStatusRowVisibility(row) {
  const action = row.querySelector('select[name="action"]')?.value || '';
  const workflow = row.querySelector('[data-status-workflow]');
  const writeback = row.querySelector('[data-status-writeback]');
  if (workflow) workflow.hidden = action !== 'start_sop' && action !== 'restart';
  if (writeback) writeback.hidden = action !== 'writeback';
}

function bindSystemConfigActions() {
  const form = $('#wmConnectionForm');
  if (!form) return;
  form.querySelector('[data-wm-save]').onclick = saveSystemConfigConnection;
  form.querySelector('[data-wm-verify]').onclick = verifySystemConfigConnection;
  form.querySelector('[data-wm-sync]').onclick = syncSystemConfigNow;
  form.querySelector('[data-wm-delete]').onclick = deleteSystemConfigConnection;
  $('#systemConfigContent')?.querySelector('[data-wm-preview-fields]')?.addEventListener('click', previewSystemConfigFields);
  $('#systemConfigContent')?.querySelector('[data-wm-provision-fields]')?.addEventListener('click', provisionSystemConfigFields);
  $('#wmStatusMappings')?.querySelector('[data-wm-save-statuses]')?.addEventListener('click', saveSystemConfigStatuses);
  $('#systemConfigContent')?.querySelector('[data-wm-add-status]')?.addEventListener('click', () => {
    const host = $('#wmStatusMappings');
    const empty = host.querySelector('.wm-empty');
    if (empty) empty.remove();
    const wrap = document.createElement('div');
    wrap.innerHTML = wmStatusRow({}, host.querySelectorAll('[data-status-row]').length);
    const row = wrap.firstElementChild;
    host.insertBefore(row, host.querySelector('.wm-actions'));
    bindStatusRow(row);
    wmSyncStatusRowVisibility(row);
  });
  $$('#wmStatusMappings [data-status-row]').forEach(bindStatusRow);
}

function bindStatusRow(row) {
  row.querySelector('select[name="action"]')?.addEventListener('change', () => wmSyncStatusRowVisibility(row));
  row.querySelector('[data-wm-remove-status]')?.addEventListener('click', () => row.remove());
  wmSyncStatusRowVisibility(row);
}

function wmConnectionPayload() {
  const form = $('#wmConnectionForm');
  return {
    id: form.elements.id.value,
    name: form.elements.name.value.trim(),
    platform: 'feishu_bitable',
    appId: form.elements.appId.value.trim(),
    appSecret: form.elements.appSecret.value.trim(),
    baseAppToken: form.elements.baseAppToken.value.trim(),
    tableId: form.elements.tableId.value.trim(),
    defaultProjectId: form.elements.defaultProjectId.value,
    allowWriteback: form.elements.allowWriteback.checked,
    enabled: form.elements.enabled.checked,
  };
}

async function saveSystemConfigConnection() {
  const button = $('#wmConnectionForm [data-wm-save]');
  if (button) button.disabled = true;
  try {
    const body = wmConnectionPayload();
    const data = await api('/api/work-management/connections', { method: 'PUT', body: JSON.stringify(body) });
    wmPageState.connection = data?.connection || { ...(wmPageState.connection || {}), ...body };
    toast('连接已保存', 'ok');
    await loadSystemConfigPage();
  } catch (error) {
    toast(error.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

async function verifySystemConfigConnection() {
  const id = wmPageState.connection?.id;
  if (!id) return;
  try {
    const data = await api(`/api/work-management/connections/${encodeURIComponent(id)}/verify`, { method: 'POST' });
    wmPageState.connection = { ...(wmPageState.connection || {}), readiness: data?.readiness || {} };
    renderSystemConfigPage();
    toast(data?.readiness?.message || '连接自检通过', data?.ok ? 'ok' : 'warn');
  } catch (error) {
    toast(error.message, 'err');
  }
}

async function syncSystemConfigNow() {
  const id = wmPageState.connection?.id;
  if (!id) return;
  const button = $('[data-wm-sync]');
  if (button) button.disabled = true;
  try {
    const data = await api(`/api/work-management/connections/${encodeURIComponent(id)}/sync`, { method: 'POST' });
    const scanned = data?.sync?.scanned ?? data?.sync?.created ?? null;
    toast(scanned == null ? (data?.message || '同步完成') : `同步完成：${scanned} 条记录`, 'ok');
  } catch (error) {
    toast(error.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

async function deleteSystemConfigConnection() {
  const id = wmPageState.connection?.id;
  if (!id) return;
  if (!await afConfirm({ title: '删除连接', message: '删除后停止外部同步与触发，已同步的 Work Item 与执行证据保留。继续？', confirmText: '删除连接', isDanger: true })) return;
  try {
    await api(`/api/work-management/connections/${encodeURIComponent(id)}`, { method: 'DELETE' });
    wmPageState = { loaded: false, connection: null, fieldMappings: [], fieldPreview: [], fieldPreviewError: '', statusMappings: [], loading: false };
    toast('连接已删除', 'ok');
    renderSystemConfigPage();
  } catch (error) {
    toast(error.message, 'err');
  }
}

async function previewSystemConfigFields() {
  const id = wmPageState.connection?.id;
  if (!id) return;
  const button = $('[data-wm-preview-fields]');
  if (button) button.disabled = true;
  try {
    const data = await api(`/api/work-management/connections/${encodeURIComponent(id)}/fields/preview`, { silent: true });
    wmPageState.fieldPreview = data?.fields || [];
    wmPageState.fieldPreviewError = '';
    renderSystemConfigPage();
    toast(data?.needsProvisioning ? '识别完成：有字段需要创建' : '识别完成：规范字段已齐全', data?.needsProvisioning ? 'warn' : 'ok');
  } catch (error) {
    wmPageState.fieldPreviewError = error.message;
    renderSystemConfigPage();
    toast(error.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

async function provisionSystemConfigFields() {
  const id = wmPageState.connection?.id;
  if (!id) return;
  const rows = wmPageState.fieldPreview || [];
  if (!rows.length) {
    toast('请先识别表结构', 'warn');
    return;
  }
  const missing = rows.filter(row => row.status === 'create');
  const message = missing.length
    ? `将在飞书表中创建 ${missing.length} 个字段：${missing.map(row => row.name).join('、')}。已有字段不会被修改。继续？`
    : '规范字段已齐全，将保存自动映射。继续？';
  if (!await afConfirm({ title: '初始化表结构', message, confirmText: '确认初始化' })) return;
  const button = $('[data-wm-provision-fields]');
  if (button) button.disabled = true;
  try {
    const data = await api(`/api/work-management/connections/${encodeURIComponent(id)}/fields/provision`, { method: 'POST' });
    wmPageState.fieldPreview = data?.fields || [];
    wmPageState.fieldPreviewError = '';
    toast(data?.message || '表结构已初始化', 'ok');
    await loadSystemConfigPage();
  } catch (error) {
    toast(error.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

function wmCollectStatuses() {
  const connection = wmPageState.connection || {};
  return $$('#wmStatusMappings [data-status-row]').map(row => {
    const rowData = {
      connectionId: connection.id || '',
      tableId: connection.tableId || '',
      externalStatus: row.querySelector('[name="externalStatus"]')?.value.trim() || '',
      action: row.querySelector('[name="action"]')?.value || 'ignore',
      awaitingApproval: !!row.querySelector('[name="awaitingApproval"]')?.checked,
    };
    const workflow = row.querySelector('[name="workflowId"]')?.value;
    if (workflow && (rowData.action === 'start_sop' || rowData.action === 'restart')) rowData.workflowId = workflow;
    const writeback = row.querySelector('[name="writebackStatus"]')?.value.trim();
    if (writeback && rowData.action === 'writeback') rowData.writebackStatus = writeback;
    return rowData;
  }).filter(row => row.externalStatus);
}

async function saveSystemConfigStatuses() {
  const id = wmPageState.connection?.id;
  if (!id) return;
  try {
    const data = await api(`/api/work-management/connections/${encodeURIComponent(id)}/status-mappings`, {
      method: 'PUT', body: JSON.stringify({ statusMappings: wmCollectStatuses() }),
    });
    wmPageState.statusMappings = data?.statusMappings || wmPageState.statusMappings;
    renderSystemConfigPage();
    toast('状态映射已保存', 'ok');
  } catch (error) {
    toast(error.message, 'err');
  }
}
