"use client";

import { useState, useEffect } from "react";
import { api } from "@/lib/api";

interface KnowledgeDoc {
  id: string;
  title: string;
  category: string;
  content: string;
}

export default function AdminKnowledgePage() {
  const [title, setTitle] = useState("");
  const [category, setCategory] = useState("diagnostic");
  const [content, setContent] = useState("");
  const [loading, setLoading] = useState(false);
  const [message, setMessage] = useState({ type: "", text: "" });
  
  const [docs, setDocs] = useState<KnowledgeDoc[]>([]);

  // Charger les documents existants au démarrage
  const loadDocs = async () => {
    try {
      const res = await api.listKnowledge();
      if (res.success && res.data) {
        setDocs(res.data as KnowledgeDoc[]);
      }
    } catch {
      console.error("Erreur chargement docs");
    }
  };

  useEffect(() => {
    loadDocs();
  }, []);

  // Lire un fichier .txt uploadé
  const handleFileUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;

    const reader = new FileReader();
    reader.onload = (event) => {
      const text = event.target?.result as string;
      setContent(text);
      // Si le titre est vide, on le déduit du nom du fichier
      if (!title) setTitle(file.name.replace(".txt", ""));
    };
    reader.readAsText(file);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!title || !content) {
      setMessage({ type: "error", text: "Le titre et le contenu sont obligatoires." });
      return;
    }

    setLoading(true);
    setMessage({ type: "", text: "" });

    try {
      // On envoie le document au backend qui va le vectoriser
      const res = await api.ingestKnowledge({
        documents: [{
          title,
          content,
          category,
          tags: [category, "admin-upload"],
          source: "manual"
        }]
      });

      if (res.success) {
        setMessage({ type: "success", text: "Document vectorisé et ajouté à la base RAG avec succès !" });
        setTitle("");
        setContent("");
        loadDocs(); // Recharger la liste
      } else {
        setMessage({ type: "error", text: res.error || "Erreur d'ingestion." });
      }
    } catch {
      setMessage({ type: "error", text: "Erreur réseau lors de l'envoi." });
    } finally {
      setLoading(false);
    }
  };

  const handleDelete = async (id: string) => {
    if (!confirm("Supprimer ce document de la base RAG ?")) return;
    try {
      await api.deleteKnowledge(id);
      loadDocs();
    } catch {
      alert("Erreur lors de la suppression");
    }
  };

  return (
    <div className="max-w-4xl">
      <h1 className="text-2xl font-bold text-slate-900 dark:text-white">Base de connaissances RAG</h1>
      <p className="mt-1 text-sm text-slate-500">Ajoutez des fiches techniques pour enrichir l'assistant IA.</p>

      <div className="mt-6 grid gap-6 md:grid-cols-2">
        {/* FORMULAIRE */}
        <div className="rounded-xl border border-slate-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
          <h2 className="text-lg font-semibold text-slate-900 dark:text-white mb-4">Nouveau document</h2>
          
          <form onSubmit={handleSubmit} className="space-y-4">
            {message.text && (
              <div className={`rounded-lg p-3 text-sm ${message.type === "success" ? "bg-emerald-50 text-emerald-700" : "bg-red-50 text-red-700"}`}>
                {message.text}
              </div>
            )}

            <div>
              <label className="mb-1 block text-sm font-medium">Titre du document</label>
              <input
                type="text"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder="Ex: Guide ASUS ROG - Erreur Q-Code 55"
                className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-800"
              />
            </div>

            <div>
              <label className="mb-1 block text-sm font-medium">Catégorie</label>
              <select
                value={category}
                onChange={(e) => setCategory(e.target.value)}
                className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-800"
              >
                <option value="diagnostic">Diagnostic</option>
                <option value="compatibilite">Compatibilité</option>
                <option value="refroidissement">Refroidissement</option>
                <option value="installation">Installation</option>
                <option value="sav">SAV / Garantie</option>
              </select>
            </div>

            <div>
              <label className="mb-1 block text-sm font-medium">Fichier .txt (optionnel)</label>
              <input
                type="file"
                accept=".txt"
                onChange={handleFileUpload}
                className="block w-full text-sm text-slate-500 file:mr-4 file:rounded-full file:border-0 file:bg-primary-50 file:px-4 file:py-2 file:text-sm file:font-semibold file:text-primary-700 hover:file:bg-primary-100 dark:file:bg-primary-900/30 dark:file:text-primary-300"
              />
            </div>

            <div>
              <label className="mb-1 block text-sm font-medium">Contenu</label>
              <textarea
                value={content}
                onChange={(e) => setContent(e.target.value)}
                placeholder="Collez le texte ici ou uploadez un fichier .txt..."
                rows={6}
                className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-800"
              />
            </div>

            <button
              type="submit"
              disabled={loading}
              className="w-full rounded-lg bg-primary-600 py-2.5 text-sm font-bold text-white hover:bg-primary-700 disabled:opacity-50"
            >
              {loading ? "Vectorisation en cours..." : "Ajouter à la base RAG"}
            </button>
          </form>
        </div>

        {/* LISTE DES DOCUMENTS */}
        <div className="rounded-xl border border-slate-200 bg-white p-6 shadow-sm dark:border-slate-800 dark:bg-slate-900">
          <h2 className="text-lg font-semibold text-slate-900 dark:text-white mb-4">Documents ({docs.length})</h2>
          <div className="space-y-3 max-h-[500px] overflow-y-auto pr-2">
            {docs.length === 0 && <p className="text-sm text-slate-500">Aucun document dans la base.</p>}
            
            {docs.map((doc) => (
              <div key={doc.id} className="flex items-start justify-between rounded-lg border border-slate-100 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-800/50">
                <div>
                  <p className="text-sm font-medium text-slate-900 dark:text-white">{doc.title}</p>
                  <p className="text-xs text-slate-500 uppercase">{doc.category}</p>
                </div>
                <button
                  onClick={() => handleDelete(doc.id)}
                  className="text-red-500 hover:text-red-700 p-1"
                  title="Supprimer"
                >
                  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M3 6h18M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"></path>
                  </svg>
                </button>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
