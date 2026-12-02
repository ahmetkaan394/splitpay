export type ApiErrorKind =
  | 'offline'
  | 'timeout'
  | 'unauthorized'
  | 'conflict'
  | 'validation'
  | 'rate_limited'
  | 'server'
  | 'invalid_response'
  | 'unknown';

export class ApiError extends Error {
  readonly kind: ApiErrorKind;
  readonly status: number | null;
  readonly code: string | null;
  readonly requestId: string | null;
  readonly retryable: boolean;

  constructor(params: {
    kind: ApiErrorKind;
    message: string;
    status?: number | null;
    code?: string | null;
    requestId?: string | null;
    retryable?: boolean;
  }) {
    super(params.message);
    this.name = 'ApiError';
    this.kind = params.kind;
    this.status = params.status ?? null;
    this.code = params.code ?? null;
    this.requestId = params.requestId ?? null;
    this.retryable =
      params.retryable ??
      (params.kind === 'offline' || params.kind === 'timeout' || params.kind === 'server');
  }
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError;
}

export function isDefinitiveUnauthorized(error: unknown): boolean {
  return isApiError(error) && (error.kind === 'unauthorized' || error.status === 401);
}

export function isRetryableNetworkError(error: unknown): boolean {
  return isApiError(error) && error.retryable;
}
