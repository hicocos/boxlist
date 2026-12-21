import { useFetch, useRouter, useT } from "~/hooks"
import { PResp, ShareInfo, ShareUpdate, Type } from "~/types"
import { handleResp, newShare, notify, r, randomPwd } from "~/utils"
import { createStore } from "solid-js/store"
import { Button, Heading } from "@hope-ui/solid"
import { MaybeLoading } from "~/components"
import { ResponsiveGrid } from "../common/ResponsiveGrid"
import { batch, createSignal, Show } from "solid-js"
import { Item } from "./Item"
import { me, userCan } from "~/store"
import { createShareExpiration, ShareExpiration } from "~/components/ShareExpiration"

const AddOrEdit = () => {
  const t = useT()
  const { params, to } = useRouter()
  const { id } = params
  const [shareLoading, loadShare] = useFetch(
    (): PResp<ShareInfo> => r.get(`/share/get?id=${id}`),
    true,
  )
  const [share, setShare] = createStore<ShareUpdate>({
    ...newShare(),
    id: "",
    accessed: 0,
  })
  const [files, setFiles] = createSignal("")
  const filesValid = () => share.files.length > 0
  const validCount = (value: number) =>
    Number.isSafeInteger(value) && value >= 0
  const expiration = createShareExpiration()
  const initEdit = async () => {
    const shareResp = await loadShare()
    handleResp(shareResp, (shareData) => {
      batch(() => {
        setShare({
          ...shareData,
          order_direction:
            shareData.order_direction.toLowerCase() as ShareInfo["order_direction"],
        })
        setFiles(shareData.files.join("\n"))
        expiration.reset(shareData.expires)
      })
    })
  }
  if (id) {
    initEdit()
  }
  const [okLoading, ok] = useFetch((): PResp<ShareInfo> => {
    return r.post(`/share/${id ? "update" : "create"}`, share)
  })
  return (
    <MaybeLoading loading={id ? shareLoading() : false}>
      <Heading mb="$2">{t(`global.${id ? "edit" : "add"}`)}</Heading>
      <ResponsiveGrid>
        <Item
          name="id"
          readonly={!userCan("customize_share_id")}
          type={Type.String}
          value={id ? (share.new_id ?? id) : (share.id ?? "")}
          valid
          placeholder={id ? id : t("shares.id_placeholder")}
          onChange={(v) => {
            if (id) {
              setShare("new_id", v)
            } else {
              setShare("id", v)
            }
          }}
        />
        <Item
          name="files"
          type={Type.MultiPath}
          value={files()}
          valid={filesValid()}
          basePath={me().base_path}
          required
          onChange={(f) => {
            setFiles(f)
            const paths = f
              .split(/\r?\n/)
              .filter((path) => path.trim().length > 0)
            setShare("files", paths)
          }}
        />
        <Item
          name="remark"
          type={Type.Text}
          value={share.remark}
          valid
          onChange={(r) => {
            setShare("remark", r)
          }}
        />
        <Item
          name="extract_folder"
          type={Type.Select}
          value={share.extract_folder}
          valid
          options="front,back"
          onChange={(o: any) => {
            setShare("extract_folder", o)
          }}
        />
        <Item
          name="order_by"
          type={Type.Select}
          value={share.order_by}
          valid
          options="name,size,modified"
          onChange={(o: any) => {
            setShare("order_by", o)
          }}
        />
        <Item
          name="order_direction"
          type={Type.Select}
          value={share.order_direction}
          valid
          options="asc,desc"
          onChange={(o: any) => {
            setShare("order_direction", o)
          }}
        />
        <Item
          name="pwd"
          type={Type.String}
          value={share.pwd}
          valid
          onChange={(p) => {
            setShare("pwd", p)
          }}
          random={randomPwd}
        />
        <Item
          name="max_accessed"
          type={Type.Number}
          value={share.max_accessed}
          valid={validCount(share.max_accessed)}
          onChange={(m) => {
            setShare("max_accessed", m)
          }}
        />
        <Show when={id}>
          <Item
            name="accessed"
            type={Type.Number}
            value={share.accessed}
            valid={validCount(share.accessed)}
            onChange={(a) => {
              setShare("accessed", a)
            }}
          />
        </Show>
        <ShareExpiration state={expiration} action={id ? "update" : "create"} />
        <Item
          name="readme"
          type={Type.Text}
          value={share.readme}
          valid
          onChange={(r) => {
            setShare("readme", r)
          }}
        />
        <Item
          name="header"
          type={Type.Text}
          value={share.header}
          valid
          onChange={(h) => {
            setShare("header", h)
          }}
        />
      </ResponsiveGrid>
      <Button
        mt="$2"
        disabled={
          !filesValid() ||
          !validCount(share.max_accessed) ||
          !validCount(share.accessed) ||
          expiration.error()
        }
        loading={okLoading()}
        onClick={async () => {
          const expires = expiration.resolve()
          if (expires === undefined) return
          setShare("expires", expires)
          const resp = await ok()
          if (resp.code === 409) {
            notify.error(t("shares.id_taken"))
            return
          }
          handleResp(resp, () => {
            notify.success(t("global.save_success"))
            to("/@manage/shares", false, { replace: true })
          })
        }}
      >
        {t(`global.${id ? "save" : "add"}`)}
      </Button>
    </MaybeLoading>
  )
}

export default AddOrEdit
