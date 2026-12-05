import { Component, type ErrorInfo, type ReactNode } from 'react';

interface State {
  hasError: boolean;
  message: string;
}

export class ErrorBoundary extends Component<{ children: ReactNode }, State> {
  state: State = { hasError: false, message: '' };

  static getDerivedStateFromError(error: Error): State {
    return {
      hasError: true,
      message: error?.message || '页面渲染出现异常',
    };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('[AGU ErrorBoundary]', error, info.componentStack);
  }

  render() {
    if (!this.state.hasError) {
      return this.props.children;
    }
    return (
      <div className="h-full w-full flex items-center justify-center bg-[#0c0f13] text-[#e6eaf0] p-6">
        <div className="max-w-md w-full rounded-[14px] border border-[#232a34] bg-[#12161c] p-6 space-y-3 shadow-2xl">
          <div className="text-[15px] font-semibold text-[#ef7a7a]">页面发生渲染异常</div>
          <div className="text-[12.5px] text-[#98a2b3] break-words">{this.state.message}</div>
          <div className="pt-2 flex items-center gap-2">
            <button
              type="button"
              onClick={() => window.location.reload()}
              className="px-3.5 py-1.5 rounded-[8px] text-[12.5px] font-medium bg-[#7aa7f7] text-[#07101c] hover:brightness-105 cursor-pointer"
            >
              刷新页面
            </button>
            <button
              type="button"
              onClick={() => this.setState({ hasError: false, message: '' })}
              className="px-3.5 py-1.5 rounded-[8px] text-[12.5px] text-[#c8d0dc] bg-[#171c23] border border-[#232a34] hover:border-[#8b95a6]/50 cursor-pointer"
            >
              尝试恢复
            </button>
          </div>
        </div>
      </div>
    );
  }
}
