<script setup lang="ts">
/**
 * 顶栏菜单搜索（对齐 ContiNew Admin UI HeaderRightBar/Search.vue）
 * - 点击触发器或 Ctrl+K 打开
 * - 按路由 meta.title 简单包含匹配，过滤 hidden
 * - 上下键选中、Enter 跳转、Esc 关闭
 * - 最多保留 5 条搜索历史，经 useStorage 写入 localStorage
 */
import type { RouteRecordRaw } from 'vue-router'
import { Icon } from '@iconify/vue'
import { useEventListener, useStorage } from '@vueuse/core'
import { useRouteStore } from '@/core/stores'
import { useResponsive } from '@/hooks/useResponsive'

defineOptions({ name: 'MenuSearch' })

interface SearchItem {
  title: string
  path: string
}

/** 菜单搜索历史 localStorage key */
const HISTORY_STORAGE_KEY = 'menu_search_history'
const MAX_HISTORY = 5

const router = useRouter()
const routeStore = useRouteStore()
const { isXs } = useResponsive()

const visible = ref(false)
const searchInput = ref<HTMLInputElement | null>(null)
const searchKeyword = ref('')
const searchHistory = useStorage<SearchItem[]>(HISTORY_STORAGE_KEY, [])
const searchResults = ref<SearchItem[]>([])
const selectedIndex = ref(-1)

function searchRoutes(keyword: string): SearchItem[] {
  const result: SearchItem[] = []
  const lowerKeyword = keyword.toLowerCase()

  const loop = (routes: RouteRecordRaw[]) => {
    routes.forEach((route) => {
      const title = route.meta?.title
      if (
        typeof title === 'string'
        && title.toLowerCase().includes(lowerKeyword)
        && !route.meta?.hidden
      ) {
        result.push({
          title,
          path: route.path,
        })
      }
      if (route.children?.length)
        loop(route.children)
    })
  }

  loop(routeStore.routes)
  return result
}

function handleSearch(keyword: string) {
  if (!keyword) {
    searchResults.value = []
    return
  }
  searchResults.value = searchRoutes(keyword)
}

function handleResultClick(item: SearchItem) {
  if (!searchHistory.value.some(history => history.path === item.path)) {
    searchHistory.value.unshift(item)
    if (searchHistory.value.length > MAX_HISTORY)
      searchHistory.value.pop()
  }
  router.push(item.path)
  visible.value = false
}

function handleHistoryClick(item: SearchItem) {
  router.push(item.path)
  visible.value = false
}

function clearHistory() {
  searchHistory.value = []
}

function openSearch() {
  visible.value = true
}

useEventListener('keydown', (e: KeyboardEvent) => {
  if (e.ctrlKey && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    visible.value = true
  }
})

function handleKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    visible.value = false
  }
  else if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (selectedIndex.value < searchResults.value.length - 1)
      selectedIndex.value++
  }
  else if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (selectedIndex.value > 0)
      selectedIndex.value--
  }
  else if (e.key === 'Enter') {
    if (selectedIndex.value >= 0 && selectedIndex.value < searchResults.value.length)
      handleResultClick(searchResults.value[selectedIndex.value]!)
  }
}

watch(visible, (newValue) => {
  if (newValue) {
    nextTick(() => {
      searchInput.value?.focus()
    })
  }
  else {
    searchResults.value = []
    searchKeyword.value = ''
    selectedIndex.value = -1
  }
})

watch(searchKeyword, (newValue) => {
  handleSearch(newValue)
})
</script>

<template>
  <div class="menu-search">
    <div
      class="menu-search__trigger"
      :class="{ 'menu-search__trigger--compact': isXs }"
      @click="openSearch"
    >
      <Icon icon="icon-park-outline:search" width="18" height="18" />
      <template v-if="!isXs">
        <span class="menu-search__text">搜索</span>
        <span class="menu-search__shortcut">Ctrl + K</span>
      </template>
    </div>

    <el-dialog
      v-model="visible"
      class="menu-search-dialog"
      width="560px"
      :show-close="false"
      :align-center="false"
      top="12vh"
      append-to-body
      @keydown="handleKeyDown"
    >
      <template #header>
        <div class="menu-search__input-wrap">
          <Icon icon="icon-park-outline:search" width="22" height="22" class="menu-search__input-icon" />
          <input
            ref="searchInput"
            v-model="searchKeyword"
            class="menu-search__input"
            placeholder="搜索页面"
            @keydown="handleKeyDown"
          >
          <div class="menu-search__esc">
            ESC 退出
          </div>
        </div>
      </template>

      <div class="menu-search__content">
        <div v-if="searchResults.length">
          <div class="menu-search__count">
            搜索到 {{ searchResults.length }} 个结果
          </div>
          <div class="menu-search__list">
            <div
              v-for="(item, index) in searchResults"
              :key="item.path"
              class="menu-search__item"
              :class="{ 'is-selected': selectedIndex === index }"
              @click="handleResultClick(item)"
            >
              <Icon icon="icon-park-outline:file-text" width="18" height="18" />
              <span class="menu-search__item-title">{{ item.title }}</span>
            </div>
          </div>
        </div>

        <div v-if="searchHistory.length" class="menu-search__history">
          <div class="menu-search__history-header">
            <span class="menu-search__history-title">搜索历史</span>
            <el-button type="primary" link size="small" @click="clearHistory">
              清空历史
            </el-button>
          </div>
          <div class="menu-search__list menu-search__list--history">
            <div
              v-for="item in searchHistory"
              :key="item.path"
              class="menu-search__item"
              @click="handleHistoryClick(item)"
            >
              <Icon icon="icon-park-outline:history" width="18" height="18" />
              <span class="menu-search__item-title">{{ item.title }}</span>
            </div>
          </div>
        </div>
      </div>

      <template #footer>
        <div class="menu-search__footer">
          <div class="menu-search__hint">
            <kbd class="menu-search__kbd">↑</kbd>
            <kbd class="menu-search__kbd">↓</kbd>
            <span>切换</span>
          </div>
          <div class="menu-search__hint">
            <kbd class="menu-search__kbd">Enter</kbd>
            <span>选择</span>
          </div>
        </div>
      </template>
    </el-dialog>
  </div>
</template>

<style lang="scss" scoped>
.menu-search {
  display: flex;
  align-items: center;
}

.menu-search__trigger {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  margin-right: 4px;
  border-radius: 8px;
  cursor: pointer;
  color: var(--el-text-color-secondary);
  background-color: var(--el-fill-color-light);
  transition: background-color 0.2s, color 0.2s;

  &:hover {
    color: var(--el-text-color-primary);
    background-color: var(--el-fill-color);
  }

  &--compact {
    padding: 8px;
    margin-right: 0;
    border-radius: 50%;
  }
}

.menu-search__text {
  line-height: 1;
  font-size: 13px;
}

.menu-search__shortcut {
  margin-left: 4px;
  padding: 2px 6px;
  font-size: 10px;
  border-radius: 4px;
  background-color: var(--el-fill-color);
  color: var(--el-text-color-secondary);
}

.menu-search__input-wrap {
  width: 100%;
  display: flex;
  align-items: center;
  position: relative;
  gap: 8px;
}

.menu-search__input-icon {
  flex-shrink: 0;
  color: var(--el-text-color-secondary);
}

.menu-search__input {
  width: 100%;
  padding: 4px 72px 4px 0;
  border: none;
  outline: none;
  font-size: 16px;
  background-color: transparent;
  color: var(--el-text-color-primary);

  &::placeholder {
    color: var(--el-text-color-placeholder);
  }
}

.menu-search__esc {
  position: absolute;
  right: 0;
  display: flex;
  align-items: center;
  padding: 4px 6px;
  font-size: 12px;
  border-radius: 6px;
  background-color: var(--el-fill-color-light);
  color: var(--el-text-color-secondary);
  white-space: nowrap;
}

.menu-search__content {
  max-height: 50vh;
  overflow-y: auto;
  min-height: 80px;
}

.menu-search__count {
  font-size: 13px;
  color: var(--el-text-color-secondary);
  margin-bottom: 8px;
}

.menu-search__list {
  display: flex;
  flex-direction: column;
  gap: 4px;

  &--history {
    gap: 4px;
  }
}

.menu-search__item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 8px;
  cursor: pointer;
  color: var(--el-text-color-secondary);
  transition: background-color 0.15s, color 0.15s;

  &:hover,
  &.is-selected {
    background-color: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }
}

.menu-search__item-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.menu-search__history {
  margin-top: 16px;
}

.menu-search__history-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}

.menu-search__history-title {
  font-size: 13px;
  color: var(--el-text-color-secondary);
}

.menu-search__footer {
  display: flex;
  justify-content: center;
  align-items: center;
  gap: 24px;
  width: 100%;
  color: var(--el-text-color-secondary);
  font-size: 12px;
}

.menu-search__hint {
  display: flex;
  align-items: center;
  gap: 8px;
}

.menu-search__kbd {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 22px;
  padding: 2px 6px;
  border-radius: 6px;
  font-size: 11px;
  font-family: inherit;
  background-color: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  border: 1px solid var(--el-border-color-lighter);
}
</style>

<style lang="scss">
.menu-search-dialog {
  .el-dialog__header {
    padding: 16px 20px;
    margin-right: 0;
    border-bottom: 1px solid var(--el-border-color-lighter);
  }

  .el-dialog__body {
    padding: 16px 20px;
  }

  .el-dialog__footer {
    padding: 12px 20px;
    border-top: 1px solid var(--el-border-color-lighter);
  }
}
</style>
