import { WorkbenchBrokerRuntime } from '@workbench/shell'

/*
 * The flagship's capability & slot broker (kernel WorkbenchBrokerRuntime): the shell, the plugin
 * runtime and the kernel slot hosts use it, and flagship code (ProjectsCapabilityHost, the
 * capability bus inspector) reaches it here.
 */
export const shellBroker = new WorkbenchBrokerRuntime()
