import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { ReactFlowProvider } from '@xyflow/react';
import { useTranslation } from 'react-i18next';
import { FlowCanvas } from './FlowCanvas';
import { NodePalette } from './NodePalette';
import { Sidebar } from './Sidebar';
import { Header } from './Header';
import { FlowTabs } from './FlowTabs';
import { NodeEditTray, type NodeScope } from './NodeEditTray';
import { SharedNodeTray } from './SharedNodeTray';
import { DebugPanel } from './DebugPanel';
import { ContextPanel } from './ContextPanel';
import { FailedPanel } from './FailedPanel';
import { useRuntimeStore } from '../store/runtimeStore';
import { PointsPanel } from './PointsPanel';
import { ConfigNodesPanel } from './ConfigNodesPanel';
import { SearchDialog } from './SearchDialog';
import { ChangesDialog } from './ChangesDialog';
import { DeploysDialog } from './DeploysDialog';
import { LibraryDialog } from './LibraryDialog';
import { AuditDialog } from './AuditDialog';
import { ParametersDialog } from './ParametersDialog';
import { DevicesDialog } from './DevicesDialog';
import { FleetDialog } from './FleetDialog';
import { UsersDialog } from './UsersDialog';
import { PasswordDialog } from './PasswordDialog';
import { ProjectDialog } from './project/ProjectDialog';
import { SidebarTabs, InfoTabIcon, DebugTabIcon, ContextTabIcon, ConfigTabIcon, FailedTabIcon, PointsTabIcon } from './SidebarTabs';
import { StatusBar } from './StatusBar';
import { ExportModal } from './ExportModal';
import { ImportModal } from './ImportModal';
import { ConflictDialog } from './ConflictDialog';
import { SubflowBar } from './SubflowBar';
import { SubflowPropertiesTray } from './SubflowPropertiesTray';
import { GroupEditTray } from './GroupEditTray';
import { useSubflowStore } from '../store/subflowStore';
import { subflowIdOf } from '../lib/subflows';
import {
  useFlowStore,
  selectCanDeploy,
  selectCanRedo,
  selectCanUndeploy,
  selectCanUndo,
  selectModifiedOtherFlows,
  useEditable,
  hasUndeployedChanges,
} from '../store/flowStore';
import { mayDeploy, mayDevelop, useAccessStore } from '../lib/access';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { NodePatch } from '../lib/flowDocument';
import { connectionsOnMissingPorts, outputPortIds } from '../schema/ports';
import { useEditorStore, type SidebarTab } from '../store/editorStore';
import { useProjectStore } from '../store/projectStore';
import { selectSharedModified, useSharedStore } from '../store/sharedStore';
import { notify } from '../store/notificationStore';
import { errorMessage } from '../utils/errors';
import { NoFlowsState } from './EmptyStates';
import { ShortcutHelp } from './ShortcutHelp';
import type { NodeContainer } from '../types/generated';
import { copySelection, deployOpenFlow, duplicateSelection, insertFromLibrary, pasteClipboard, shareConfigNode } from '../store/editorActions';
import { useEditorShortcuts } from '../hooks/useEditorShortcuts';

export function FlowEditor() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { flowId, subflowId } = useParams<{ flowId: string; subflowId: string }>();

  const flows = useFlowStore((state) => state.flows);
  const flowsLoading = useFlowStore((state) => state.flowsLoading);
  const flowsError = useFlowStore((state) => state.flowsError);
  const selectedFlowId = useFlowStore((state) => state.selectedFlowId);
  const flow = useFlowStore((state) => state.flow);
  const flowError = useFlowStore((state) => state.flowError);
  const subflow = useFlowStore((state) => state.subflow);
  const selectSubflow = useFlowStore((state) => state.selectSubflow);
  const loadSubflows = useSubflowStore((state) => state.loadSubflows);
  const createSubflow = useSubflowStore((state) => state.createSubflow);
  const deleteSubflow = useSubflowStore((state) => state.deleteSubflow);
  const usersOf = useSubflowStore((state) => state.usersOf);
  const saveState = useFlowStore((state) => state.saveState);
  const saveError = useFlowStore((state) => state.saveError);
  const conflict = useFlowStore((state) => state.conflict);
  const access = useAccessStore();
  const editable = useEditable();
  const deployer = mayDeploy(access, flow?.id);
  const canDeploy = useFlowStore(selectCanDeploy) && deployer;
  const canUndeploy = useFlowStore(selectCanUndeploy) && deployer;
  const canUndo = useFlowStore(selectCanUndo) && editable;
  const canRedo = useFlowStore(selectCanRedo) && editable;
  const hasChanges = useFlowStore(hasUndeployedChanges);

  const loadFlows = useFlowStore((state) => state.loadFlows);
  const loadNodeTypes = useNodeTypesStore((state) => state.loadNodeTypes);
  const selectFlow = useFlowStore((state) => state.selectFlow);
  const createFlow = useFlowStore((state) => state.createFlow);
  const deleteFlow = useFlowStore((state) => state.deleteFlow);
  const deployAll = useFlowStore((state) => state.deployAll);
  const restartAll = useFlowStore((state) => state.restartAll);
  const deployMode = useFlowStore((state) => state.deployMode);
  const setDeployMode = useFlowStore((state) => state.setDeployMode);
  const undeploy = useFlowStore((state) => state.undeploy);
  const undo = useFlowStore((state) => state.undo);
  const redo = useFlowStore((state) => state.redo);
  const flushSave = useFlowStore((state) => state.flushSave);
  const updateNode = useFlowStore((state) => state.updateNode);
  const renameFlowById = useFlowStore((state) => state.renameFlowById);
  const duplicateFlow = useFlowStore((state) => state.duplicateFlow);
  const reorderFlows = useFlowStore((state) => state.reorderFlows);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const removeNodes = useFlowStore((state) => state.removeNodes);

  const sidebarTab = useEditorStore((state) => state.sidebarTab);
  const toggleSidebarTab = useEditorStore((state) => state.toggleSidebarTab);
  const configNodeId = useEditorStore((state) => state.configNodeId);
  const sharedConfigId = useEditorStore((state) => state.sharedConfigId);
  const openSharedConfig = useEditorStore((state) => state.openSharedConfig);
  const loadShared = useSharedStore((state) => state.load);
  const sharedModified = useSharedStore(selectSharedModified);
  const closeConfig = useEditorStore((state) => state.closeConfig);
  const showExport = useEditorStore((state) => state.showExport);
  const showImport = useEditorStore((state) => state.showImport);
  const setShowExport = useEditorStore((state) => state.setShowExport);
  const setShowImport = useEditorStore((state) => state.setShowImport);
  const showShortcuts = useEditorStore((state) => state.showShortcuts);
  const setShowShortcuts = useEditorStore((state) => state.setShowShortcuts);
  const resetForFlow = useEditorStore((state) => state.resetForFlow);
  const searchQuery = useEditorStore((state) => state.searchQuery);
  const openSearch = useEditorStore((state) => state.openSearch);
  const closeSearch = useEditorStore((state) => state.closeSearch);
  const showChanges = useEditorStore((state) => state.showChanges);
  const setShowChanges = useEditorStore((state) => state.setShowChanges);
  const showDeploys = useEditorStore((state) => state.showDeploys);
  const setShowDeploys = useEditorStore((state) => state.setShowDeploys);
  const showLibrary = useEditorStore((state) => state.showLibrary);
  const setShowLibrary = useEditorStore((state) => state.setShowLibrary);
  const [showDevices, setShowDevices] = useState(false);
  const [showFleet, setShowFleet] = useState(false);
  const [showUsers, setShowUsers] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [showAudit, setShowAudit] = useState(false);
  const [showParameters, setShowParameters] = useState(false);
  const showVersions = useEditorStore((state) => state.showVersions);
  const setShowVersions = useEditorStore((state) => state.setShowVersions);
  const closeVersions = useCallback(() => setShowVersions(false), [setShowVersions]);
  const requestReveal = useEditorStore((state) => state.requestReveal);
  const lastFlowId = useRef<string | null>(null);
  if (flowId) lastFlowId.current = flowId;
  const configGroupId = useEditorStore((state) => state.configGroupId);
  const showSubflowProperties = useEditorStore((state) => state.showSubflowProperties);
  const setShowSubflowProperties = useEditorStore((state) => state.setShowSubflowProperties);

  // Initial data.
  useEffect(() => {
    void loadFlows();
    void loadNodeTypes();
    void loadSubflows();
    void loadShared();
  }, [loadFlows, loadNodeTypes, loadSubflows, loadShared]);

  // The URL is the source of truth for which flow or subflow is open.
  useEffect(() => {
    resetForFlow();
    if (subflowId) void selectSubflow(subflowId);
    else void selectFlow(flowId ?? null);
  }, [flowId, subflowId, selectFlow, selectSubflow, resetForFlow]);

  // With nothing in the URL, open the first flow (Node-RED opens its first tab).
  useEffect(() => {
    if (!flowId && !subflowId && flows.length > 0) {
      navigate(`/flow/${flows[0].id}`, { replace: true });
    }
  }, [flowId, subflowId, flows, navigate]);

  // A branch switch or merge can take the open flow or subflow away: go to another one.
  const drafts = useProjectStore((state) => state.drafts);
  useEffect(() => {
    if (drafts === 0) return;
    const known = subflowId ? useSubflowStore.getState().subflows : useFlowStore.getState().flows;
    if ((subflowId || flowId) && !known.some(({ id }) => id === (subflowId ?? flowId))) navigate('/', { replace: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [drafts]);

  const editSubflow = useCallback((id: string) => navigate(`/subflow/${id}`), [navigate]);

  /** Shows a node of any flow or subflow on the canvas, opening its flow first. A config node of all flows is on no canvas: its tray opens. */
  const revealNode = useCallback(
    (container: NodeContainer, nodeId: string, openConfig = false) => {
      closeSearch();
      if (container.kind === 'shared') {
        openSharedConfig(nodeId);
        return;
      }
      requestReveal({ containerId: container.id, nodeIds: [nodeId], openConfig });
      if (container.id !== (subflowId ?? flowId)) navigate(`/${container.kind === 'subflow' ? 'subflow' : 'flow'}/${container.id}`);
    },
    [closeSearch, openSharedConfig, requestReveal, subflowId, flowId, navigate]
  );
  const openNode = useCallback((container: NodeContainer, nodeId: string) => revealNode(container, nodeId, true), [revealNode]);

  const subflowActions = useMemo(
    () => ({
      onCreate: async () => {
        try {
          const created = await createSubflow({ name: t('subflow.defaultName') });
          navigate(`/subflow/${created.id}`);
        } catch (error) {
          notify('error', t('toast.subflowCreateFailed', { message: errorMessage(error) }));
        }
      },
      onEdit: editSubflow,
      onDelete: async (id: string) => {
        const target = useSubflowStore.getState().subflows.find((sf) => sf.id === id);
        const name = target?.name || id;
        try {
          await flushSave(); // the open flow may just have got or lost an instance
          const users = await usersOf(id);
          if (users.length > 0) {
            notify('warning', t('subflow.inUse', { name, users: users.join(', ') }));
            return;
          }
          if (!window.confirm(t('subflow.confirmDelete', { name }))) return;
          await deleteSubflow(id);
          notify('success', t('toast.subflowDeleted'));
          if (id === subflowId) navigate('/', { replace: true });
        } catch (error) {
          notify('error', t('toast.subflowDeleteFailed', { message: errorMessage(error) }));
        }
      },
    }),
    [createSubflow, deleteSubflow, usersOf, flushSave, editSubflow, navigate, subflowId, t]
  );

  const leaveSubflow = useCallback(() => {
    // Back to the flow that was open before, else the first one.
    const target = flows.find((f) => f.id === lastFlowId.current) || flows[0];
    navigate(target ? `/flow/${target.id}` : '/');
  }, [flows, navigate]);

  // Never lose a pending autosave to a reload or tab close.
  useEffect(() => {
    const onPageHide = () => {
      void flushSave({ keepalive: true });
    };
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      if (useFlowStore.getState().saveState === 'idle') return;
      void flushSave({ keepalive: true });
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('pagehide', onPageHide);
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => {
      window.removeEventListener('pagehide', onPageHide);
      window.removeEventListener('beforeunload', onBeforeUnload);
    };
  }, [flushSave]);

  const handleDuplicateFlow = useCallback(
    async (id: string) => {
      try {
        const copy = await duplicateFlow(id);
        notify('success', t('toast.flowDuplicated', { name: copy.name }));
        navigate(`/flow/${copy.id}`);
      } catch (error) {
        notify('error', t('toast.flowDuplicateFailed', { message: errorMessage(error) }));
      }
    },
    [duplicateFlow, navigate, t]
  );

  const shortcutExport = useCallback(() => {
    if (flow) setShowExport(true);
  }, [flow, setShowExport]);
  const shortcutHelp = useCallback(() => setShowShortcuts(true), [setShowShortcuts]);
  const shortcutPaste = useCallback(() => {
    pasteClipboard();
  }, []);
  const shortcutCopy = useCallback(() => {
    copySelection();
  }, []);
  const shortcutDuplicate = useCallback(() => {
    duplicateSelection();
  }, []);
  const shortcutSearch = useCallback(() => openSearch(), [openSearch]);

  const handleSelectFlow = useCallback(
    (id: string) => {
      if (id !== flowId) navigate(`/flow/${id}`);
    },
    [flowId, navigate]
  );

  const handleCreateFlow = useCallback(async () => {
    try {
      const created = await createFlow(t('tabs.defaultName'));
      navigate(`/flow/${created.id}`);
    } catch (error) {
      notify('error', t('toast.flowCreateFailed', { message: errorMessage(error) }));
    }
  }, [createFlow, navigate, t]);

  const handleDeleteFlow = useCallback(
    async (id: string) => {
      const target = flows.find((f) => f.id === id);
      if (!target) return;
      if (!window.confirm(t('tabs.confirmDelete', { name: target.name }))) return;
      try {
        await deleteFlow(id);
        notify('success', t('toast.flowDeleted'));
        if (id === flowId) navigate('/', { replace: true });
      } catch (error) {
        notify('error', t('toast.flowDeleteFailed', { message: errorMessage(error) }));
      }
    },
    [flows, flowId, deleteFlow, navigate, t]
  );

  const otherModified = useMemo(() => selectModifiedOtherFlows({ flows, selectedFlowId }).filter(({ id }) => mayDeploy(access, id)).length, [flows, selectedFlowId, access]);
  /** What "deploy all" takes besides the open flow. */
  const modifiedFlows = otherModified + (sharedModified && mayDeploy(access) ? 1 : 0);

  const handleDeployAll = useCallback(async () => {
    try {
      const count = await deployAll();
      notify('success', count > 0 ? t('toast.deployedAll', { count }) : t('configNodes.deployed'));
    } catch (error) {
      notify('error', t('toast.deployFailed', { message: errorMessage(error) }));
    }
  }, [deployAll, t]);

  const shortcutDeploy = useCallback(() => {
    if (subflow) {
      if (modifiedFlows > 0) void handleDeployAll();
    } else if (canDeploy) void deployOpenFlow();
  }, [subflow, modifiedFlows, handleDeployAll, canDeploy]);

  useEditorShortcuts({
    undo,
    redo,
    deploy: shortcutDeploy,
    exportFlow: shortcutExport,
    help: shortcutHelp,
    copy: shortcutCopy,
    paste: shortcutPaste,
    duplicate: shortcutDuplicate,
    search: shortcutSearch,
  });

  const runningFlows = useMemo(() => flows.filter((f) => f.status === 'running' && mayDeploy(access, f.id)).length, [flows, access]);

  const handleRestartAll = useCallback(async () => {
    try {
      const count = await restartAll();
      notify('success', t('toast.restartedAll', { count }));
    } catch (error) {
      notify('error', t('toast.deployFailed', { message: errorMessage(error) }));
    }
  }, [restartAll, t]);

  const handleUndeploy = useCallback(async () => {
    try {
      await undeploy();
      notify('success', t('toast.stopped'));
    } catch (error) {
      notify('error', t('toast.stopFailed', { message: errorMessage(error) }));
    }
  }, [undeploy, t]);

  const handleFlowImported = useCallback(
    (id: string) => {
      notify('success', t('toast.imported'));
      // A file with only subflows creates no flow: they are in the palette now.
      if (id) navigate(`/flow/${id}`);
    },
    [navigate, t]
  );

  const configNode = configNodeId && flow ? flow.nodes[configNodeId] : null;
  const configSubflowId = configNode ? subflowIdOf(configNode.type) : null;
  const configGroup = configGroupId && flow?.groups ? flow.groups[configGroupId] : null;

  const handleSaveNodeConfig = useCallback(
    (patch: NodePatch, scope?: NodeScope) => {
      if (configNodeId && flow) {
        const metadata = nodeTypes.find((nt) => nt.type === flow.nodes[configNodeId]?.type);
        // Outputs can depend on the config (Switch rules): connections on
        // ports that no longer exist go away in the same undo step.
        const dangling = metadata ? connectionsOnMissingPorts(flow.connections, configNodeId, outputPortIds(metadata, patch.config)) : [];
        updateNode(configNodeId, patch, { removeConnections: dangling.map((c) => c.id) });
        if (dangling.length > 0) notify('info', t('toast.connectionsRemoved', { count: dangling.length }));
      }
      closeConfig();
      if (configNodeId && scope === 'shared') void shareConfigNode(configNodeId);
    },
    [configNodeId, flow, nodeTypes, updateNode, closeConfig, t]
  );

  const handleDeleteConfiguredNode = useCallback(() => {
    if (configNodeId) removeNodes([configNodeId]);
    closeConfig();
  }, [configNodeId, removeNodes, closeConfig]);

  const failedTotal = useRuntimeStore((state) => (flow ? state.failed[flow.id]?.total : undefined));
  const sidebarTabs = useMemo(
    () => [
      { id: 'info' as SidebarTab, label: t('sidebar.info'), icon: <InfoTabIcon />, content: <Sidebar /> },
      { id: 'debug' as SidebarTab, label: t('sidebar.debug'), icon: <DebugTabIcon />, content: <DebugPanel flowId={flow?.id} /> },
      { id: 'context' as SidebarTab, label: t('sidebar.context'), icon: <ContextTabIcon />, content: <ContextPanel /> },
      { id: 'config' as SidebarTab, label: t('sidebar.configNodes'), icon: <ConfigTabIcon />, content: <ConfigNodesPanel onOpen={openNode} /> },
      { id: 'points' as SidebarTab, label: t('sidebar.points'), icon: <PointsTabIcon />, content: <PointsPanel onOpen={openNode} /> },
      { id: 'failed' as SidebarTab, label: t('failed.title'), icon: <FailedTabIcon />, content: <FailedPanel onOpen={openNode} />, badge: failedTotal },
    ],
    [t, flow?.id, openNode, failedTotal]
  );

  if (flowsLoading && flows.length === 0) {
    return (
      <div className="flex h-full w-full items-center justify-center">
        <div className="text-muted">{t('app.loadingFlows')}</div>
      </div>
    );
  }

  if (flowsError && flows.length === 0) {
    return (
      <div className="flex h-full w-full flex-col items-center justify-center gap-3">
        <div className="text-danger-text">{t('app.loadError', { message: flowsError })}</div>
        <button className="px-3 py-1.5 text-xs bg-accent text-accent-fg rounded" onClick={() => void loadFlows()}>
          {t('app.retry')}
        </button>
      </div>
    );
  }

  return (
    <div className="flex flex-col h-full w-full overflow-hidden">
      <ConflictDialog />
      <Header
        hasFlow={!!flow && !subflow}
        inSubflow={!!subflow}
        hasChanges={hasChanges}
        canDeploy={canDeploy}
        canUndeploy={canUndeploy}
        canUndo={canUndo}
        canRedo={canRedo}
        modifiedFlows={modifiedFlows}
        onDeploy={() => void deployOpenFlow()}
        onDeployAll={handleDeployAll}
        onRestartAll={handleRestartAll}
        runningFlows={runningFlows}
        deployMode={deployMode}
        onDeployModeChange={setDeployMode}
        onUndeploy={handleUndeploy}
        onUndo={undo}
        onRedo={redo}
        deployDenied={!!flow && !subflow && !deployer}
        onExport={() => setShowExport(true)}
        onImport={() => setShowImport(true)}
        onSearch={() => openSearch()}
        onLibrary={() => setShowLibrary(true)}
        onVersions={() => setShowVersions(true)}
        onDevices={() => setShowDevices(true)}
        onFleet={() => setShowFleet(true)}
        onUsers={() => setShowUsers(true)}
        onPassword={() => setShowPassword(true)}
        onAudit={() => setShowAudit(true)}
        onParameters={() => setShowParameters(true)}
        onShortcuts={() => setShowShortcuts(true)}
        onShowChanges={() => setShowChanges(true)}
        onShowDeploys={() => setShowDeploys(true)}
      />

      <div className="flex flex-1 overflow-hidden">
        <div className="w-64 bg-panel border-r border-line overflow-y-auto shrink-0">
          <NodePalette subflowActions={subflowActions} />
        </div>

        <div className="flex-1 flex flex-col overflow-hidden">
          <FlowTabs
            flows={flows}
            selectedFlowId={subflowId ? null : flowId ?? null}
            onSelectFlow={handleSelectFlow}
            onCreateFlow={handleCreateFlow}
            onDeleteFlow={handleDeleteFlow}
            onRenameFlow={(id, name) => void renameFlowById(id, name)}
            onDuplicateFlow={(id) => void handleDuplicateFlow(id)}
            onReorderFlows={(ids) => void reorderFlows(ids)}
          />

          <div className="flex-1 overflow-hidden">
            {flows.length === 0 && !subflowId ? (
              <NoFlowsState onCreate={() => void handleCreateFlow()} onImport={() => setShowImport(true)} />
            ) : flowError ? (
              <div className="flex h-full w-full items-center justify-center bg-canvas">
                <div className="text-danger-text text-sm">{flowError}</div>
              </div>
            ) : (
              <div className="flex flex-col h-full">
                {subflow && flow && <SubflowBar subflow={subflow} flow={flow} onBack={leaveSubflow} />}
                <div className="flex-1 overflow-hidden">
                  <ReactFlowProvider>
                    <FlowCanvas flow={flow} onEditSubflow={editSubflow} />
                  </ReactFlowProvider>
                </div>
              </div>
            )}
          </div>
        </div>

        <SidebarTabs activeTabId={sidebarTab} onSelectTab={(id) => toggleSidebarTab(id as SidebarTab)} tabs={sidebarTabs} />
      </div>

      <StatusBar flow={flow} saveState={saveState} saveError={conflict ? t('conflict.title') : saveError} />

      {configGroup && <GroupEditTray key={configGroup.id} group={configGroup} onClose={closeConfig} />}

      {subflow && showSubflowProperties && <SubflowPropertiesTray key={subflow.id} subflow={subflow} onClose={() => setShowSubflowProperties(false)} />}

      {configNode && (
        <NodeEditTray
          key={configNode.id}
          node={configNode}
          scope={subflow ? undefined : 'flow'}
          canMove={mayDevelop(access)}
          readOnly={!editable}
          onEditSubflow={configSubflowId ? () => editSubflow(configSubflowId) : undefined}
          onClose={closeConfig}
          onSave={handleSaveNodeConfig}
          onDelete={handleDeleteConfiguredNode}
        />
      )}

      {sharedConfigId && <SharedNodeTray key={sharedConfigId} nodeId={sharedConfigId} onClose={closeConfig} />}

      {flow && !subflow && <ExportModal flowId={flow.id} flowName={flow.name} isOpen={showExport} onClose={() => setShowExport(false)} />}

      <ImportModal isOpen={showImport} onClose={() => setShowImport(false)} onFlowImported={handleFlowImported} />

      {searchQuery !== null && <SearchDialog key={searchQuery} initialQuery={searchQuery} onClose={closeSearch} onPick={revealNode} />}

      {showChanges && flow && !subflow && (
        <ChangesDialog
          flow={flow}
          canDeploy={canDeploy}
          onDeploy={() => void deployOpenFlow()}
          onClose={() => setShowChanges(false)}
          onPick={(nodeId) => {
            setShowChanges(false);
            revealNode({ kind: 'flow', id: flow.id, name: flow.name }, nodeId);
          }}
        />
      )}

      {showDeploys && flow && !subflow && <DeploysDialog flow={flow} onClose={() => setShowDeploys(false)} />}

      {showLibrary && (
        <LibraryDialog
          kind="flows"
          onClose={() => setShowLibrary(false)}
          onPick={async (path) => {
            await insertFromLibrary(path);
          }}
          disabled={!flow}
        />
      )}

      {showParameters && <ParametersDialog onClose={() => setShowParameters(false)} />}
      {showAudit && <AuditDialog onClose={() => setShowAudit(false)} />}
      {showUsers && <UsersDialog onClose={() => setShowUsers(false)} />}
      {showPassword && <PasswordDialog onClose={() => setShowPassword(false)} />}
      {showDevices && <DevicesDialog onClose={() => setShowDevices(false)} />}
      {showFleet && <FleetDialog onClose={() => setShowFleet(false)} />}
      {showVersions && <ProjectDialog onClose={closeVersions} />}

      <ShortcutHelp isOpen={showShortcuts} onClose={() => setShowShortcuts(false)} />
    </div>
  );
}
