export class ApiError extends Error {
  constructor(status, message, code, data) {
    super(message)
    this.status = status
    this.code = code
    this.data = data
  }
}

async function call(method, path, body) {
  const opt = { method, headers: {}, credentials: 'same-origin' }
  if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json'
    opt.body = JSON.stringify(body)
  }
  let res
  try {
    res = await fetch(path, opt)
  } catch {
    throw new ApiError(0, 'Сервер мониторинга не отвечает. Проверьте сеть.')
  }
  let data = null
  try { data = await res.json() } catch { /* пустой ответ */ }
  if (!res.ok) {
    if (res.status === 401 && path !== '/api/login') window.dispatchEvent(new Event('sentra:logout'))
    throw new ApiError(res.status, data?.error || `Ошибка ${res.status}`, data?.code, data)
  }
  return data
}

export const api = {
  me: () => call('GET', '/api/me'),
  login: (login, password) => call('POST', '/api/login', { login, password }),
  logout: () => call('POST', '/api/logout'),
  password: (old, nw) => call('POST', '/api/password', { old, new: nw }),
  users: () => call('GET', '/api/users'),
  createUser: (login, password, role) => call('POST', '/api/users', { login, password, role }),
  updateUser: (id, body) => call('PATCH', `/api/users/${id}`, body),
  deleteUser: (id) => call('DELETE', `/api/users/${id}`),
  addIP: (addr, name) => call('POST', '/api/ip', { addr, name }),
  addService: (service) => call('POST', '/api/services', service),
  hosts: () => call('GET', '/api/hosts'),
  host: (id) => call('GET', `/api/hosts/${id}`),
  savePortNames: (id, names) => call('PUT', `/api/hosts/${id}/port-names`, names),
  windowsEvents: (id) => call('GET', `/api/hosts/${id}/windows-events`),
  rename: (id, name) => call('PATCH', `/api/hosts/${id}`, { name }),
  setNote: (id, note) => call('PATCH', `/api/hosts/${id}`, { note }),
  credentials: (id) => call('GET', `/api/hosts/${id}/credentials`),
  saveCredentials: (id, login, password) => call('PUT', `/api/hosts/${id}/credentials`, { login, password }),
  deleteCredentials: (id) => call('DELETE', `/api/hosts/${id}/credentials`),
  revealCredentials: (id, code) => call('POST', `/api/hosts/${id}/credentials/reveal`, { code }),
  twoFactor: () => call('GET', '/api/2fa'),
  twoFactorSetup: (password) => call('POST', '/api/2fa/setup', { password }),
  twoFactorConfirm: (code) => call('POST', '/api/2fa/confirm', { code }),
  twoFactorDisable: (password, code) => call('POST', '/api/2fa/disable', { password, code }),
  resetTwoFactor: (id) => call('DELETE', `/api/users/${id}/2fa`),
  remove: (id) => call('DELETE', `/api/hosts/${id}`),
  chart: (id, m, range, iface) => call('GET', `/api/hosts/${id}/chart?m=${m}&range=${range}${iface ? `&iface=${encodeURIComponent(iface)}` : ''}`),
  enroll: () => call('POST', '/api/enroll'),
  problems: (state = 'open', days = 30, host = '') => call('GET', `/api/problems?state=${state}&days=${days}${host ? `&host=${host}` : ''}`),
  ack: (id, comment) => call('POST', `/api/problems/${id}/ack`, { comment }),
  maintenance: (id, minutes, comment) => call('POST', `/api/hosts/${id}/maintenance`, { minutes, comment }),
  inet: () => call('GET', '/api/inet'),
  wan: () => call('GET', '/api/inet/wan'),
  inetSave: (body) => call('PUT', '/api/inet', body),
  inetOutages: (days = 30) => call('GET', `/api/inet/outages?days=${days}`),
  netmap: () => call('GET', '/api/netmap'),
  netmapScan: (body) => call('POST', '/api/netmap/scan', body),
  netmapProbe: (ip, add) => call('POST', '/api/netmap/devices', { ip, add }),
  netmapSchedule: (body) => call('PUT', '/api/netmap/schedule', body),
  netmapNetworks: (addr, community) => call('POST', '/api/netmap/networks', { addr, community }),
  netmapHide: (ids, hidden) => call('POST', '/api/netmap/hidden', { ids, hidden }),
  netmapStop: () => call('DELETE', '/api/netmap/scan'),
  netmapEdit: (nodes) => call('PATCH', '/api/netmap/nodes', nodes),
  netmapLink: (link) => call('PUT', '/api/netmap/links', link),
  netmapReset: (view = '') => call('DELETE', `/api/netmap/layout${view ? `?view=${view}` : ''}`),
  pveList: () => call('GET', '/api/pve'),
  pveAdd: (body) => call('POST', '/api/pve', body),
  pveDelete: (id) => call('DELETE', `/api/pve/${id}`),
  pveTrust: (id) => call('POST', `/api/pve/${id}/trust`),
  pbsList: () => call('GET', '/api/pbs'),
  pbsAdd: (body) => call('POST', '/api/pbs', body),
  vmwList: () => call('GET', '/api/vmware'),
  vmwAdd: (body) => call('POST', '/api/vmware', body),
  vmwDelete: (id) => call('DELETE', `/api/vmware/${id}`),
  vmwTrust: (id) => call('POST', `/api/vmware/${id}/trust`),
  snmpList: () => call('GET', '/api/snmp'),
  snmpAdd: (body) => call('POST', '/api/snmp', body),
  snmpUpdate: (id, body) => call('PUT', `/api/snmp/${id}`, body),
  snmpDelete: (id) => call('DELETE', `/api/snmp/${id}`),
}
