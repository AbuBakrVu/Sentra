import AddIP from './AddIP.jsx'
import AddService from './AddService.jsx'
import AddServer from './AddServer.jsx'
import AddProxmox from './AddProxmox.jsx'
import AddPBS from './AddPBS.jsx'
import AddVMware from './AddVMware.jsx'
import AddSNMP from './AddSNMP.jsx'
import { InternetSetup } from './Internet.jsx'

// Форма подключения для окна каталога. Отдельных страниц у способов подключения нет.
export function equipmentSetup(path) {
  const snmpDevice = path.match(/^\/add\/snmp\/(mikrotik|usergate|nas|other)$/)?.[1]
  if (snmpDevice) return <AddSNMP key={snmpDevice} initialDevice={snmpDevice} />

  switch (path) {
    case '/add/service': return <AddService />
    case '/add/ip': return <AddIP />
    case '/add/linux': return <AddServer />
    case '/add/proxmox': return <AddProxmox />
    case '/add/pbs': return <AddPBS />
    case '/add/vmware': return <AddVMware />
    case '/add/vmware/esxi': return <AddVMware key="esxi" initialTarget="esxi" />
    case '/add/snmp': return <AddSNMP />
    case '/internet': return <InternetSetup />
    default: return null
  }
}
