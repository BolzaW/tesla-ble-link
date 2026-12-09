#!/usr/bin/env bash
# ==============================================================================
# tesla-ble-link - Interactive Release & Version Bump Script (Bash / WSL)
# ==============================================================================
# Usage: ./scripts/release.sh
# ==============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

MAIN_GO="$REPO_ROOT/cmd/tesla-ble-link/main.go"

CYAN='\033[0;36m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
GRAY='\033[0;90m'
BOLD='\033[1m'
NC='\033[0m'

write_header() {
    echo ""
    echo -e "${CYAN}==========================================================${NC}"
    echo -e "${CYAN}  $1${NC}"
    echo -e "${CYAN}==========================================================${NC}"
    echo ""
}

get_current_version() {
    local ve
    ver=$(grep -m1 -E '^var version = "[^"]+"' "$MAIN_GO" | sed -E 's/^var version = "([^"]+)".*/\1/')
    if [[ -z "$ver" ]]; then
        echo -e "${RED}Impossible de lire la version dans $MAIN_GO${NC}" >&2
        exit 1
    fi
    echo "$ver"
}

set_project_version() {
    local new_ver="$1"
    sed -i -E "0,/^var version = \"[^\"]+\"/s//var version = \"${new_ver}\"/" "$MAIN_GO"
}

write_header "tesla-ble-link - Assistant de Release GitHub"

CURRENT_BRANCH="$(git rev-parse --abbrev-ref HEAD)"
CURRENT_VERSION="$(get_current_version)"
DEFAULT_RELEASE_VERSION="${CURRENT_VERSION%%-dev*}"

echo -e "Branche actuelle : ${YELLOW}${CURRENT_BRANCH}${NC}"
echo -e "Version actuelle : ${YELLOW}${CURRENT_VERSION}${NC}"
echo ""

if [[ -n "$(git status --porcelain)" ]]; then
    echo -e "${YELLOW}⚠️  Attention : le dépôt contient des modifications non commitées :${NC}"
    git status --short
    echo ""
    read -r -p "Continuer quand même ? [y/N] " CONTINUE_DIRTY
    if [[ ! "$CONTINUE_DIRTY" =~ ^[yY]$ ]]; then
        echo -e "${RED}Annulé. Commite ou stash tes modifications d'abord.${NC}"
        exit 1
    fi
    echo ""
fi

# ------------------------------------------------------------------------------
# 0) Vérification rapide Go (vet + tests)
# ------------------------------------------------------------------------------
if command -v go >/dev/null 2>&1 || [[ -x /usr/local/go/bin/go ]]; then
    GO_BIN="$(command -v go 2>/dev/null || echo /usr/local/go/bin/go)"
    echo -e "${CYAN}0) Vérification go vet & go test -race...${NC}"
    "$GO_BIN" vet ./...
    "$GO_BIN" test -race ./...
    echo -e "${GREEN}   -> Tests OK.${NC}"
    echo ""
fi

# ------------------------------------------------------------------------------
# 1) Version à publie
# ------------------------------------------------------------------------------
read -r -p "1) Quelle version publier ? (Entrée pour '$DEFAULT_RELEASE_VERSION') " INPUT_VERSION
if [[ -z "${INPUT_VERSION// }" ]]; then
    RELEASE_VERSION="$DEFAULT_RELEASE_VERSION"
else
    RELEASE_VERSION="${INPUT_VERSION#"${INPUT_VERSION%%[![:space:]]*}"}"
    RELEASE_VERSION="${RELEASE_VERSION%"${RELEASE_VERSION##*[![:space:]]}"}"
    RELEASE_VERSION="${RELEASE_VERSION#[vV]}"
fi

if [[ ! "$RELEASE_VERSION" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
    echo -e "${RED}❌ Format de version invalide '$RELEASE_VERSION'. Attendu : X.Y.Z (ex: 1.0.0)${NC}"
    exit 1
fi

MAJOR="${BASH_REMATCH[1]}"
MINOR="${BASH_REMATCH[2]}"
PATCH="${BASH_REMATCH[3]}"

# ------------------------------------------------------------------------------
# 2) Confirmation du tag
# ------------------------------------------------------------------------------
DEFAULT_TAG="v${RELEASE_VERSION}"
read -r -p "2) Confirmer le tag '$DEFAULT_TAG' ? ([Y/n] ou saisir un tag personnalisé) " CONFIRM_TAG

if [[ -z "${CONFIRM_TAG// }" || "$CONFIRM_TAG" =~ ^[yY]$ ]]; then
    TAG_NAME="$DEFAULT_TAG"
elif [[ "$CONFIRM_TAG" =~ ^[nN]$ ]]; then
    read -r -p "   Saisir le tag souhaité (ex: v$RELEASE_VERSION) : " CUSTOM_TAG
    if [[ -z "${CUSTOM_TAG// }" ]]; then
        echo -e "${RED}❌ Annulé : aucun tag fourni.${NC}"
        exit 1
    fi
    TAG_NAME="${CUSTOM_TAG}"
else
    TAG_NAME="${CONFIRM_TAG}"
fi

if [[ -n "$(git tag -l "$TAG_NAME")" ]]; then
    echo -e "${RED}❌ Erreur : le tag '$TAG_NAME' existe déjà en local !${NC}"
    echo -e "${YELLOW}   Supprime-le avec 'git tag -d $TAG_NAME' si tu veux le recréer.${NC}"
    exit 1
fi

# ------------------------------------------------------------------------------
# 3 & 4) Mise à jour de la version & création du tag Git
# ------------------------------------------------------------------------------
echo ""
echo -e "${CYAN}3) Mise à jour de la version vers '$RELEASE_VERSION'...${NC}"
set_project_version "$RELEASE_VERSION"

RELEASE_COMMIT_CREATED=false
if [[ -n "$(git status --porcelain "$MAIN_GO")" ]]; then
    git add "$MAIN_GO"
    git commit -m "chore(release): prepare $TAG_NAME"
    RELEASE_COMMIT_CREATED=true
    echo -e "${GREEN}   -> Commit de release créé (version $RELEASE_VERSION).${NC}"
else
    echo -e "${GREEN}   -> Version déjà à $RELEASE_VERSION (aucun commit nécessaire).${NC}"
fi

echo -e "${CYAN}4) Création du tag Git '$TAG_NAME'...${NC}"
git tag -a "$TAG_NAME" -m "Release $TAG_NAME"
echo -e "${GREEN}   -> Tag '$TAG_NAME' créé en local sur $(git rev-parse --short HEAD).${NC}"

NEXT_MINOR=$((MINOR + 1))
NEXT_DEV_VERSION="${MAJOR}.${NEXT_MINOR}.0-dev"

# ------------------------------------------------------------------------------
# 5) Confirmation avant push GitHub
# ------------------------------------------------------------------------------
echo ""
echo -e "${GRAY}----------------------------------------------------------${NC}"
echo -e "${BOLD}  Récapitulatif avant publication sur GitHub :${NC}"
echo -e "  • Version de release  : ${GREEN}${RELEASE_VERSION}${NC}"
echo -e "  • Tag Git             : ${GREEN}${TAG_NAME}${NC}"
echo -e "  • Cibles CI           : ${CYAN}linux-arm64, linux-armv7, linux-amd64${NC}"
echo -e "  • Branche             : ${YELLOW}${CURRENT_BRANCH}${NC}"
echo -e "  • Prochaine -dev      : ${CYAN}${NEXT_DEV_VERSION}${NC}"
echo -e "${GRAY}----------------------------------------------------------${NC}"
echo ""

read -r -p "5) Confirmer la publication GitHub (push branche + tag '$TAG_NAME') ? [y/N] " CONFIRM_PUSH
if [[ ! "$CONFIRM_PUSH" =~ ^[yY]$ ]]; then
    echo ""
    echo -e "${YELLOW}⏪ Annulation demandée : nettoyage du tag local...${NC}"
    git tag -d "$TAG_NAME" >/dev/null
    if [[ "$RELEASE_COMMIT_CREATED" == true ]]; then
        git reset --hard HEAD~1 >/dev/null
        echo -e "${YELLOW}   -> Commit de release annulé (retour à $CURRENT_VERSION).${NC}"
    fi
    echo -e "${RED}Annulé proprement. Rien n'a été poussé sur GitHub.${NC}"
    exit 0
fi

# ------------------------------------------------------------------------------
# 6) Push du tag et de la branche
# ------------------------------------------------------------------------------
echo ""
echo -e "${CYAN}6) Push de la branche '$CURRENT_BRANCH' et du tag '$TAG_NAME'...${NC}"
git push origin "$CURRENT_BRANCH"
git push origin "$TAG_NAME"
echo -e "${GREEN}   -> Tag '$TAG_NAME' poussé ! Le workflow GitHub Actions Release est déclenché.${NC}"

# ------------------------------------------------------------------------------
# 7 & 8) Passage à la prochaine version -dev
# ------------------------------------------------------------------------------
echo ""
echo -e "${CYAN}7) Passage à la version de développement '$NEXT_DEV_VERSION'...${NC}"
set_project_version "$NEXT_DEV_VERSION"
git add "$MAIN_GO"
git commit -m "chore: bump version to $NEXT_DEV_VERSION"
git push origin "$CURRENT_BRANCH"

write_header "🎉 Release publiée avec succès !"
echo -e "  • Release             : ${GREEN}${TAG_NAME} (v${RELEASE_VERSION})${NC}"
echo -e "  • Branche ${CURRENT_BRANCH}        : ${CYAN}${NEXT_DEV_VERSION}${NC}"
echo -e "  • Suivi build Actions : ${YELLOW}https://github.com/BolzaW/tesla-ble-link/actions${NC}"
echo ""
