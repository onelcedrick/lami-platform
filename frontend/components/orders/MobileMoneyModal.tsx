"use client";

import { useState } from "react";
import { MOBILE_MONEY_PROVIDERS, formatAriary } from "@/lib/currency";

export interface PayDeliveryInfo {
  mode: "delivery" | "pickup";
  address?: { street: string; city: string; phone?: string };
}

interface MobileMoneyModalProps {
  orderNumber: string;
  amount: number;
  onClose: () => void;
  onConfirm: (method: string, phone: string, delivery: PayDeliveryInfo) => Promise<void>;
}

export default function MobileMoneyModal({
  orderNumber,
  amount,
  onClose,
  onConfirm,
}: MobileMoneyModalProps) {
  const [method, setMethod] = useState<string>("");
  const [phone, setPhone] = useState("");
  const [deliveryMode, setDeliveryMode] = useState<"delivery" | "pickup">("delivery");
  const [street, setStreet] = useState("");
  const [city, setCity] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const isStore = method === "store";
  const selected = MOBILE_MONEY_PROVIDERS.find((p) => p.id === method);
  const needsAddress = !isStore && deliveryMode === "delivery";

  const handleSubmit = async () => {
    if (!method) {
      setError("Choisissez un mode de paiement");
      return;
    }
    const digits = phone.replace(/\s/g, "");
    if (!isStore && digits.length < 9) {
      setError("Numero de telephone invalide");
      return;
    }
    if (needsAddress && (street.trim().length < 3 || city.trim().length < 2)) {
      setError("Renseignez une adresse de livraison complete (rue et ville)");
      return;
    }
    setLoading(true);
    setError("");
    try {
      await onConfirm(method, isStore ? "" : digits, {
        mode: isStore ? "pickup" : deliveryMode,
        address: needsAddress
          ? { street: street.trim(), city: city.trim(), phone: digits || undefined }
          : undefined,
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : "Erreur de paiement");
    } finally {
      setLoading(false);
    }
  };

  const optionCard = (active: boolean) =>
    `flex w-full items-center gap-3 rounded-xl border px-4 py-3 text-left transition ${
      active
        ? "border-primary-500 bg-primary-500/10"
        : "border-slate-700 bg-slate-800/80 hover:border-slate-600"
    }`;

  return (
    <div className="fixed inset-0 z-[60] flex items-end justify-center bg-black/50 sm:items-center">
      <div className="w-full max-w-md rounded-t-2xl border border-slate-700 bg-slate-900 shadow-2xl sm:rounded-2xl">
        <div className="flex items-center justify-between border-b border-slate-700 px-5 py-4">
          <h2 className="text-lg font-semibold text-white">Paiement</h2>
          <button type="button" onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white" aria-label="Fermer">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
              <path d="M18 6 6 18M6 6l12 12" />
            </svg>
          </button>
        </div>

        <div className="max-h-[70vh] overflow-y-auto px-5 py-4">
          <p className="text-sm text-slate-400">
            Commande <span className="font-medium text-primary-400">#{orderNumber}</span>{" · "}
            <span className="font-semibold text-primary-400">{formatAriary(amount)}</span>
          </p>

          <p className="mt-4 mb-2 text-xs font-medium uppercase tracking-wider text-slate-500">Mode de paiement</p>
          <div className="space-y-2">
            {MOBILE_MONEY_PROVIDERS.map((p) => (
              <button
                key={p.id}
                type="button"
                onClick={() => {
                  setMethod(p.id);
                  if (!phone) setPhone(p.prefix);
                }}
                className={optionCard(method === p.id)}
              >
                <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full text-sm font-bold text-white" style={{ backgroundColor: p.color }}>
                  {p.id === "mvola" ? (
                    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                      <rect x="5" y="2" width="14" height="20" rx="2" />
                      <path d="M12 18h.01" />
                    </svg>
                  ) : (
                    p.name.charAt(0)
                  )}
                </span>
                <div className="flex-1">
                  <p className="font-medium text-white">{p.name}</p>
                  <p className="text-xs text-slate-400">Prefixe automatique : {p.prefix}</p>
                </div>
                <span className={`h-5 w-5 rounded-full border-2 ${method === p.id ? "border-primary-500 bg-primary-500" : "border-slate-500"}`} />
              </button>
            ))}

            <button type="button" onClick={() => setMethod("store")} className={optionCard(isStore)}>
              <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-amber-500 text-sm font-bold text-white">
                <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                  <path d="M3 9l1-5h16l1 5" />
                  <path d="M4 9v11h16V9" />
                  <path d="M9 20v-6h6v6" />
                </svg>
              </span>
              <div className="flex-1">
                <p className="font-medium text-white">Payer en boutique</p>
                <p className="text-xs text-slate-400">Reglez en especes au comptoir L&apos;AMI</p>
              </div>
              <span className={`h-5 w-5 rounded-full border-2 ${isStore ? "border-primary-500 bg-primary-500" : "border-slate-500"}`} />
            </button>
          </div>

          {selected && (
            <div className="mt-4">
              <label className="mb-1.5 block text-xs font-medium text-slate-400">Numero {selected.name}</label>
              <input
                type="tel"
                value={phone}
                onChange={(e) => setPhone(e.target.value)}
                placeholder={`${selected.prefix} xx xxx xx`}
                className="w-full rounded-xl border border-slate-600 bg-slate-800 px-4 py-3 text-sm text-white placeholder:text-slate-500 focus:border-primary-500 focus:outline-none"
              />
            </div>
          )}

          {selected && (
            <div className="mt-4">
              <p className="mb-2 text-xs font-medium uppercase tracking-wider text-slate-500">Recuperation de la commande</p>
              <div className="grid grid-cols-2 gap-2">
                <button type="button" onClick={() => setDeliveryMode("delivery")} className={optionCard(deliveryMode === "delivery")}>
                  <p className="text-sm font-medium text-white">Livraison a domicile</p>
                </button>
                <button type="button" onClick={() => setDeliveryMode("pickup")} className={optionCard(deliveryMode === "pickup")}>
                  <p className="text-sm font-medium text-white">Retrait en boutique</p>
                </button>
              </div>

              {needsAddress && (
                <div className="mt-3 space-y-2">
                  <input type="text" value={street} onChange={(e) => setStreet(e.target.value)} placeholder="Rue / quartier" className="w-full rounded-xl border border-slate-600 bg-slate-800 px-4 py-3 text-sm text-white placeholder:text-slate-500 focus:border-primary-500 focus:outline-none" />
                  <input type="text" value={city} onChange={(e) => setCity(e.target.value)} placeholder="Ville (ex: Toamasina)" className="w-full rounded-xl border border-slate-600 bg-slate-800 px-4 py-3 text-sm text-white placeholder:text-slate-500 focus:border-primary-500 focus:outline-none" />
                </div>
              )}
            </div>
          )}

          {isStore && (
            <p className="mt-4 rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-300">
              Vous pourrez recuperer votre commande a la boutique L&apos;AMI (Toamasina). La facture sera disponible dans votre compte.
            </p>
          )}

          {error && <p className="mt-3 text-sm text-red-400">{error}</p>}

          <button type="button" onClick={handleSubmit} disabled={loading || !method} className="mt-5 w-full rounded-xl bg-emerald-500 py-3.5 text-sm font-semibold text-white transition hover:bg-emerald-600 disabled:opacity-50">
            {loading ? "Traitement..." : isStore ? "Confirmer (paiement en boutique)" : `Payer ${formatAriary(amount)}`}
          </button>

          {!isStore && <p className="mt-3 text-center text-[11px] text-slate-500">Vous recevrez une notification sur votre telephone pour valider le paiement.</p>}
        </div>
      </div>
    </div>
  );
}
