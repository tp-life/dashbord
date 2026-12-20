import { createWorkbenchApp } from '@workbench/shell'
import { scheduleModule } from '@workbench-modules/schedule'

createWorkbenchApp({
  modules: [scheduleModule],
}).mount('#root')
