export type User = {
  id: string;
  email: string;
  created_at: string;
};

export type Tokens = {
  access_token: string;
  token_type: string;
  expires_in: number;
  refresh_token: string;
};

export type AuthResponse = {
  user: User;
  tokens: Tokens;
};

export type RefreshResponse = {
  tokens: Tokens;
};

export type InstallmentStatus = 'pending' | 'paid';

export type Installment = {
  id: string;
  purchase_id: string;
  sequence: number;
  amount_cents: number;
  due_date: string;
  status: InstallmentStatus;
  paid_at: string | null;
};

export type PurchaseDetail = {
  id: string;
  merchant_name: string;
  amount_cents: number;
  currency: string;
  created_at: string;
  installments: Installment[];
};

export type PurchaseListItem = {
  id: string;
  merchant_name: string;
  amount_cents: number;
  currency: string;
  created_at: string;
  paid_installments_count: number;
  total_installments_count: number;
  remaining_cents: number;
};

export type PurchasesListResponse = {
  purchases: PurchaseListItem[];
};

export type UpcomingInstallment = {
  id: string;
  purchase_id: string;
  merchant_name: string;
  sequence: number;
  amount_cents: number;
  due_date: string;
  status: InstallmentStatus;
};

export type DashboardResponse = {
  outstanding_balance_cents: number;
  currency: string;
  upcoming_installments: UpcomingInstallment[];
};

export type CreatePurchaseRequest = {
  merchant_name: string;
  amount_cents: number;
};

export type ApiErrorBody = {
  error: {
    code: string;
    message: string;
    request_id: string;
  };
};
