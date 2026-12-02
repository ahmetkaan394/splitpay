import { apiRequest } from '@/api/client';
import type {
  CreatePurchaseRequest,
  DashboardResponse,
  Installment,
  PurchaseDetail,
  PurchasesListResponse,
} from '@/api/types';

export async function getDashboard(generation?: number): Promise<DashboardResponse> {
  return apiRequest<DashboardResponse>('/api/v1/dashboard', {
    method: 'GET',
    auth: true,
    generation,
  });
}

export async function listPurchases(generation?: number): Promise<PurchasesListResponse> {
  return apiRequest<PurchasesListResponse>('/api/v1/purchases', {
    method: 'GET',
    auth: true,
    generation,
  });
}

export async function getPurchase(id: string, generation?: number): Promise<PurchaseDetail> {
  return apiRequest<PurchaseDetail>(`/api/v1/purchases/${id}`, {
    method: 'GET',
    auth: true,
    generation,
  });
}

export async function createPurchase(
  body: CreatePurchaseRequest,
  idempotencyKey: string,
  generation?: number,
): Promise<PurchaseDetail> {
  return apiRequest<PurchaseDetail>('/api/v1/purchases', {
    method: 'POST',
    auth: true,
    body,
    headers: { 'Idempotency-Key': idempotencyKey },
    generation,
  });
}

export async function payInstallment(id: string, generation?: number): Promise<Installment> {
  return apiRequest<Installment>(`/api/v1/installments/${id}/pay`, {
    method: 'POST',
    auth: true,
    generation,
  });
}
