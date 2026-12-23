import { useEffect } from 'react';
import { Routes, Route, Navigate } from 'react-router-dom';
import { FlowEditor } from './components/FlowEditor';
import { ToastHost } from './components/ToastNotification';
import { TokenPrompt } from './components/TokenPrompt';
import { StyleGuide } from './pages/StyleGuide';
import { leaveEditorIfClosed } from './lib/access';
import { bindServerEvents } from './store/bindServerEvents';
import { keepUnsaved } from './store/flowStore';

function App() {
  useEffect(() => bindServerEvents(), []);
  useEffect(() => void leaveEditorIfClosed(), []);

  return (
    <div className="h-screen w-full bg-app text-fg">
      <Routes>
        <Route path="/flow/:flowId" element={<FlowEditor />} />
        <Route path="/subflow/:subflowId" element={<FlowEditor />} />
        <Route path="/" element={<FlowEditor />} />
        <Route path="/styleguide" element={<StyleGuide />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
      <ToastHost />
      <TokenPrompt onLeave={keepUnsaved} />
    </div>
  );
}

export default App;
