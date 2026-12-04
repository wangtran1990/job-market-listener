import { ToastProvider } from "./components/Toast";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { Router } from "./router";

export function App() {
  return (
    <ToastProvider>
      <ErrorBoundary fallback={<div>Application error. Please refresh.</div>}>
        <Router />
      </ErrorBoundary>
    </ToastProvider>
  );
}
